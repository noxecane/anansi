# Server

`cmd/server/main.go` reads config, connects to what the app needs, builds the router and
serves until the process is told to stop, then shuts down cleanly. Every app's `main` has
this shape.

## Config

One `Env` struct in `internal/config/env.go` holds every environment variable the app
reads, so there's one place to look. `Load` reads `.env` (or the file it's given) when there
is one, then the environment, into it. Tests use `LoadTest`, which finds the repo's
`.env` from any package; CI sets the environment instead ([ci.md](ci.md)).

```go
package config

import (
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"time"

	"github.com/joho/godotenv"
	"github.com/kelseyhightower/envconfig"
)

type Env struct {
	AppEnv string `default:"dev" split_words:"true"` // dev, test or production
	Name   string `required:"true"`                  // the service's name, in logs and Loki
	Port   int    `required:"true"`

	PostgresHost     string `required:"true" split_words:"true"`
	PostgresPort     int    `default:"5432" split_words:"true"`
	PostgresUser     string `required:"true" split_words:"true"`
	PostgresPassword string `required:"true" split_words:"true"`
	PostgresDatabase string `required:"true" split_words:"true"`
	PostgresSSLMode  string `default:"require" envconfig:"POSTGRES_SSL_MODE"` // disable locally

	RedisHost     string `required:"true" split_words:"true"`
	RedisPort     int    `default:"6379" split_words:"true"`
	RedisUser     string `split_words:"true"`
	RedisPassword string `split_words:"true"`
	RedisDB       int    `split_words:"true"`
	RedisTLS      bool   `envconfig:"REDIS_TLS"`

	LokiURL string `split_words:"true"` // empty: logs go to stdout only

	SessionTimeout time.Duration `default:"720h" split_words:"true"`
}

// Load reads an env file, if there is one, then the environment, into an Env. The
// file is .env unless another is given. A variable already set in the environment
// wins over the file.
func Load(file ...string) (Env, error) {
	if err := godotenv.Load(file...); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Env{}, err
	}

	var env Env
	err := envconfig.Process("", &env)
	return env, err
}

// LoadTest is Load for tests: .env at the repo root, found from this source file's
// path, since tests run from their package's directory.
func LoadTest() (Env, error) {
	_, file, _, _ := runtime.Caller(0) // internal/config/env.go
	return Load(filepath.Join(filepath.Dir(file), "..", "..", ".env"))
}
```

- **Connections are split into parts** (`POSTGRES_HOST`, `POSTGRES_USER`, …), not one URL:
  each part can be set, rotated or recombined on its own (another database on the same
  server, a migration user next to the app's), and a password needs no URL escaping.
  `PostgresURL` and `RedisOptions` (database.md) put them back together.
- Keep a working local set in `.env.example`; never commit `.env`.

## main.go

`anansi`, `loki`, `logs`, `sessions` and `tokens` are `github.com/noxecane/anansi/...`; `redis`
is `github.com/redis/go-redis/v9`; `chi` is `github.com/go-chi/chi/v5` and `middleware` is
`github.com/go-chi/chi/v5/middleware`. `stack` is in middleware.md and `pages` in web.md;
`health` is the app's own handler (see below).

```go
func main() {
	env, err := config.Load()
	if err != nil {
		panic(err)
	}

	// logs to stdout, and to Loki when LOKI_URL is set (see anansi's README, Log)
	shipper := loki.New(loki.Config{
		URL:    env.LokiURL,
		Labels: map[string]string{"service": env.Name, "env": env.AppEnv},
	})
	log := anansi.NewLogger(env.Name, shipper)

	// cancelled on SIGINT or SIGTERM, which starts the shutdown
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := config.SetupDB(ctx, env) // database.md: connects and migrates
	if err != nil {
		panic(err)
	}
	defer db.Close()

	rdb := redis.NewClient(config.RedisOptions(env)) // database.md
	if err := rdb.Ping(ctx).Err(); err != nil {
		panic(err)
	}
	defer rdb.Close()

	sessionManager := sessions.NewManager(tokens.NewStore(rdb), sessions.Config{
		IsProduction:   env.AppEnv == "production",
		CookieDuration: env.SessionTimeout,
		BearerDuration: env.SessionTimeout,
	})

	router := chi.NewRouter()
	// probes and static files skip the logged stack (see below)
	router.Get("/health", health(db, rdb))
	router.With(middleware.Compress(5)).
		Handle("/public/*", http.StripPrefix("/public/", http.FileServer(http.Dir("public"))))
	router.Group(func(app chi.Router) {
		stack(app, env, log, sessionManager) // middleware.md
		pages.Routes(app, db, rdb)           // web.md
	})

	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", env.Port),
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()

		// finish the requests in flight, for at most 5s
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutCtx); err != nil {
			log.Err(err).Msg("could not shut down cleanly")
		}
	}()

	log.Info().Msgf("serving %s on :%d", env.Name, env.Port)
	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		log.Err(err).Msg("could not start the server")
		stop()
	}
	<-stopped

	// the last lines, to Loki, for at most 5s
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelFlush()
	shipper.Close(flushCtx)
}
```

## Choices that matter

- **Boot fails loudly.** A missing variable, an unreachable database or a failed migration
  panics at boot, before the server takes traffic, instead of failing on first use. A
  missing variable's error names it. Never start half-working.
- **Shutdown waits.** `ListenAndServe` returns as soon as shutdown begins; `main` waits on
  `stopped` so requests in flight finish, then flushes the logs. Without the wait the
  process exits mid-request and the last log lines never reach Loki.
- **`ReadHeaderTimeout` is set.** Without it a client can hold a connection open forever by
  sending headers slowly.
- **`/health` checks what the app can't work without** (database, Redis) and answers 200 or
  503, nothing more: no user, no page. Its checks use `r.Context()`, which `net/http`
  cancels when the prober gives up and closes the connection, so the prober's timeout
  (`timeout_seconds` in the app spec, [deploy.md](deploy.md)) is the deadline.
- **Probes and static files sit outside the stack.** A load balancer checks `/health`
  every few seconds and every page pulls several assets; through `requests.Log` each of
  those requests writes two lines, burying the ones that matter. They skip Recoverer and
  Timeout too, which neither needs: `net/http` recovers a panic itself, logging it and
  closing the connection. Pages stay inside the group and are logged, the 404 page
  included: chi runs a `NotFound` registered on the group through the group's middleware.
- **Background jobs run in the same process** under the same `ctx`, so they stop with the
  server. Each run of a job starts its own trace, so its lines share a `trace_id`:
  `ctx := logs.Start(ctx, log.With().Str("job", "nightly-sync").Logger(), "", paths...)`.
