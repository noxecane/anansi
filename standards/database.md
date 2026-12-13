# Database

PostgreSQL through [Bun](https://bun.uptrace.dev) on pgx, with plain SQL migrations that run
at boot. Redis holds sessions and other short-lived state.

## Setup

`internal/config/postgres.go`:

```go
package config

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// SetupDB connects to Postgres and runs the migrations in sql/, so the server
// never starts on a schema it doesn't expect.
func SetupDB(ctx context.Context, env Env) (*bun.DB, error) {
	if err := Migrate(env); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}

	pool, err := pgxpool.New(ctx, PostgresURL(env, "postgres"))
	if err != nil {
		return nil, err
	}
	db := bun.NewDB(stdlib.OpenDBFromPool(pool), pgdialect.New())
	return db, db.PingContext(ctx)
}

// Migrate applies the migrations in sql/ that haven't run yet.
func Migrate(env Env) error {
	dir, err := MigrationsDir()
	if err != nil {
		return err
	}

	m, err := migrate.New("file://"+dir, PostgresURL(env, "pgx5"))
	if err != nil {
		return err
	}
	defer m.Close()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}

// PostgresURL puts the connection's parts back together; scheme is "postgres"
// for pgx, "pgx5" for golang-migrate.
func PostgresURL(env Env, scheme string) string {
	u := url.URL{
		Scheme:   scheme,
		User:     url.UserPassword(env.PostgresUser, env.PostgresPassword),
		Host:     net.JoinHostPort(env.PostgresHost, strconv.Itoa(env.PostgresPort)),
		Path:     env.PostgresDatabase,
		RawQuery: url.Values{"sslmode": {env.PostgresSSLMode}}.Encode(),
	}
	return u.String()
}

// MigrationsDir is MIGRATIONS_DIR when set, else sql/ at the repo root, found
// from this source file's path so it works from any working directory (tests
// run from their package's directory). Set MIGRATIONS_DIR when the binary runs
// without its source tree, e.g. in a container, or is built with -trimpath.
func MigrationsDir() (string, error) {
	if dir := os.Getenv("MIGRATIONS_DIR"); dir != "" {
		return filepath.Abs(dir)
	}
	_, file, _, _ := runtime.Caller(0) // internal/config/postgres.go
	return filepath.Abs(filepath.Join(filepath.Dir(file), "..", "..", "sql"))
}
```

`internal/config/redis.go`:

```go
// RedisOptions puts the Redis connection's parts back together.
func RedisOptions(env Env) *redis.Options {
	opts := &redis.Options{
		Addr:     net.JoinHostPort(env.RedisHost, strconv.Itoa(env.RedisPort)),
		Username: env.RedisUser,
		Password: env.RedisPassword,
		DB:       env.RedisDB,
	}
	if env.RedisTLS {
		opts.TLSConfig = &tls.Config{ServerName: env.RedisHost}
	}
	return opts
}
```

`redis` is `github.com/redis/go-redis/v9`, the client anansi's `tokens` store takes.

Add the dependencies with `go get github.com/jackc/pgx/v5@latest github.com/uptrace/bun
github.com/golang-migrate/migrate/v4`, then `go mod tidy` for the rest. Migration files are
`sql/0001_<name>.up.sql` (and `.down.sql`), applied in order, each once.

## Domain rules the database enforces

When a domain rule can be written as a constraint, write it in the migration and give it a
name: an email belongs to one account (`UNIQUE`), a score belongs to a real player (a
foreign key), a balance never goes below zero (`CHECK`). Then, in the system's package
(`internal/accounts/` and the like, [engineering.md](engineering.md)), turn that
constraint's refusal into the domain's own error, by name. The rule is enforced in one
place, and the code says which rule a refusal broke.

```sql
CREATE TABLE users (
    id    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email text NOT NULL,
    name  text NOT NULL,
    CONSTRAINT users_email_key UNIQUE (email)
);
```

In `internal/config/postgres.go` (importing `github.com/jackc/pgx/v5/pgconn`):

```go
// Violates reports whether err is Postgres refusing a write because of the named
// constraint: a UNIQUE, a foreign key, or a CHECK.
func Violates(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "23") && pgErr.ConstraintName == constraint
}
```

In the system package:

```go
// ErrEmailTaken means another account already has the email.
var ErrEmailTaken = errors.New("accounts: email already has an account")

func (s *Service) Create(ctx context.Context, email, name string) error {
	_, err := s.db.NewInsert().Model(&User{Email: email, Name: name}).Exec(ctx)
	if config.Violates(err, "users_email_key") {
		return ErrEmailTaken
	}
	return err
}
```

The page turns `ErrEmailTaken` into a message for the visitor ([web.md](web.md)).

- **Every domain constraint gets a name and an error.** A refusal the code doesn't map is a
  constraint nobody expected to fire: a bug, answered as a 500.
- **Write and catch; don't check first.** Another request can take the email between a
  check and an insert. The constraint is the only check that holds.
- **`NOT NULL` isn't mapped.** A missing value is caught by the form's own checks before
  the write; if one reaches the database, it's a bug.

## Choices that matter

- **Before launch there is one schema version.** Change the existing migration files in
  place and recreate the local database; don't add a migration per change. Incremental
  migrations begin once there's a live database whose data must survive.
- **Seeding isn't production code.** Sample content is a script run by hand, outside the
  server binary. Rows the app can't run without are created by a migration and checked at
  boot.
- **Flat structs, explicit joins.** No Bun relations: a joined field comes back as a column
  alias on a one-level struct (see engineering.md).
- **The SQL is the schema's documentation.** Constraints, foreign keys and checks go in the
  database, not only in Go.

## Tests

- **Against a real Postgres and Redis**, never mocks. A test helper loads the same `Env`
  from a `.env.test` pointing at a test database, and calls `t.Skip` when `POSTGRES_HOST`
  isn't set, so a fresh clone still builds and tests.
- **Each test creates what it needs and removes it**, using keys and ids no other test uses.
  Never truncate tables or flush Redis: test packages run in parallel against the same
  database, and a flush in one deletes another's data mid-test.
- **Point tests at their own database** (a separate Postgres database, a separate Redis db
  number), never the one you develop against.
