# Changelog

## v0.23.1

- **v1.0.0-rc1 to rc4 are retracted.** They were never released, but the Go proxy still
  lists them; `go get @master` named builds after them. Their tags are deleted.
- **The standards cover a new app's first steps:** tests and CI config ([ci.md](standards/ci.md)),
  `Load` with an optional file, an empty `sql/`, a 404 handler, toast.js, and an app without
  sign-in. Docs only; no API changes.

## v0.23.0

Most of v0.22's API is removed or reshaped. Routine app code (config, static files, cookies,
migrations, the middleware stack) is no longer in anansi: [`standards/`](standards/) has
snippets to copy. The tables below map each v0.22 API to what to write instead.

### Before you deploy

- **Everyone signs in again once.** Session tokens are now random per sign-in, stored in a new
  Redis layout; tokens issued by v0.22 no longer resolve.
- **Redis 6.2 or later**, not Redis Cluster: the session store uses `GETDEL`, `KEEPTTL` and Lua
  scripts that touch keys they don't declare.
- **Go 1.25 or later** (`go.mod` says `go 1.25.0`).
- **Upgrade services that call each other together.** Service tokens use octonet's format and
  older anansi tokens don't decode. `X-Request-Id` and `X-Origin-Service` are no longer sent;
  calls carry a service token and a `traceparent` instead.
- **Log queries need the new field names.** Request lines are `req`/`res`, errors are an `err`
  object, and every line of a request or job has `trace_id` (see [Log fields](#log-fields)).
- **The `http_request_duration_seconds` Prometheus metric is gone** (see [`responses`](#responses)).
- **Dependencies anansi no longer brings in:** godotenv, envconfig, golang-migrate, lib/pq,
  ozzo-validation, mold, mapstructure, prometheus/client_golang, rs/cors and ksuid. If your app
  imports one of them, `go mod tidy` adds it to your own `go.mod`. The standards use some of
  them in app code: godotenv and envconfig for config, golang-migrate for migrations,
  mapstructure and ozzo-validation for input.

### Added

- `api.Receive`, `CallerOf`, `RequireUser`, `RequireService`: one middleware that says who made a
  request, a signed-in user, a calling service, or both. `sessions.Resolver` plugs sessions in.
- `api.RecovererHTML`: error pages for browsers and HTMX requests, JSON for everything else.
- `ajax.Client`: an `http.Client` that signs each call with a fresh service token, acting for the
  current request's user (or `client.For(user)`), and continues the trace.
- `jwt.Key` and `jwt.KeyMap`: pick a caller's key by the token's `kid`, as octonet does.
- `logs`: octonet's log fields, with credentials fingerprinted and named body fields redacted;
  `logs.Start` for traces in requests and jobs.
- `loki`: ships log lines to Grafana Loki, batched, without blocking writes.
- Many sessions per key: a user signed in on two devices has two sessions; `Revoke(key)` ends
  them all.

### Migration

Signatures below are abbreviated. Each new name is documented in the [README](README.md).

#### Root package

| v0.22 | v0.23 |
|---|---|
| `NewLogger(service)` | Unchanged; `NewLogger(service, extra ...io.Writer)` also writes to e.g. a `loki.Writer` |
| `LoadEnv(&env)` | Your own `config.Load()` with envconfig and godotenv ([server.md](standards/server.md)) |
| `WithCancel(ctx)` | `signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)` ([server.md](standards/server.md)); `WithCancel` also caught `SIGHUP` and `SIGQUIT` |
| `DumpLog` | Removed. Mount `/health` and static files outside the logged stack instead ([server.md](standards/server.md)) |
| `SimpleMap(m)` | Removed; build the `map[string]any` yourself |
| `Encrypt`, `Decrypt` | Removed; they used `golang.org/x/crypto/nacl/secretbox`, which you need to read values they sealed |
| `RandomBytes`, `RandomString` | `crypto/rand` with `encoding/hex` |
| `Slugify` | Removed |
| `ParseISO`, `ISO_FORMATS` | `time.Parse` with each layout you accept (`ISO_FORMATS` was `2006-01-02T15:04:05.000Z`, `2006-01-02`, `2006-01-02T15:04:05`). `ParseISO` returned a zero time and no error when every format failed |

#### `api`

| v0.22 | v0.23 |
|---|---|
| `Load`, `LoadBearer`, `LoadCookie`, `LoadHeadless` | `Receive` in the stack, then `CallerOf[U](ctx).User`. `Receive` doesn't answer 401 for a missing session; put `RequireUser[U]` on routes that need a user |
| `Headless(manager)` | `Receive` with `Scheme` and `Keys`; `RequireService` to demand a service |
| `ReadJSON(r, &v)` | `json.NewDecoder(r.Body).Decode(&v)`, then the `problems` helper for ozzo's `Validate()` ([web.md](standards/web.md#reading-input)). `ReadJSON` also answered 415 for a non-JSON `Content-Type`; check it yourself if you need to |
| `QueryParam(r, &v)` | `decode(r.URL.Query(), &v)` and `problems(v)`, two helpers you copy from [web.md](standards/web.md#reading-input): mapstructure by `json` tag, then ozzo |
| `IDParam(r, name)`, `StringParam` | `chi.URLParam(r, name)`, with `strconv` for ids |
| `Success(r, w, v)` | `responses.Send(w, http.StatusOK, body)` with your own marshalled body |
| `Recoverer(env)` | Unchanged; place it under `middleware.Timeout` ([middleware.md](standards/middleware.md)) |

#### `ajax`

| v0.22 | v0.23 |
|---|---|
| `NewClient(conf) Client` | `NewClient(config) *Client`, an `http.Client` |
| `Config{Secret, Service, HeadlessScheme, HeadlessDuration}` | `Config{Service, Scheme, Key, Duration}`: `Secret` is now `Key`, `HeadlessScheme` is `Scheme`, `HeadlessDuration` is `Duration` (default 10s, was 1m). `Service` is also the token's `kid`, so receivers key this service's secret by its name in `jwt.KeyMap` |
| `NewRequest(r, ...)` | `http.NewRequestWithContext(r.Context(), ...)`, then `client.Do(req)`: acts for the user `api.Receive` found. The user's own `Authorization` header is no longer forwarded; the receiver reads the user from the service token with `api.Receive` |
| `NewHeadlessRequest(r, ..., session, ...)`, `NewBaseRequest(ctx, ..., session, ...)` | `client.For(user).Do(req)`; `For(nil)` for no user |
| `NextRequestID`, `ErrNoRequestID`, `ErrNoAuthentication` | Removed; `logs.TraceID(ctx)` ties a call's lines together |

#### `jwt`

| v0.22 | v0.23 |
|---|---|
| `Encode(secret, t, v)` | `Encode(secret, ttl, v, kid)`; `""` for no `kid` |
| `Decode(secret, token, &v) error` | `Decode(jwt.Key(secret), token, &v) (kid, error)`, or `jwt.KeyMap(keys)` |
| `CustomClaim` | Removed; claims decode through `v`'s JSON tags |

#### `sessions`

| v0.22 | v0.23 |
|---|---|
| `NewManager(store, secret, config)` | `NewManager(store, config)` |
| `Config.HeadlessScheme`, `HeadlessDuration`, `DefaultHeadlessScheme` | Removed; services call with service tokens |
| `NewHeadlessSession(v)` | Removed; use `ajax.Client` |
| `NewSession(ctx, sessionID, v)` | `NewSession(ctx, key, v)`: a new token per call, and the key's other sessions keep working |
| `ToAuth(w, token, isHeadless)` | `ToAuth(w, token)` |
| `FromAuth`, `Load`, `LogoutAuth` | Bearer tokens only; any other scheme is `ErrUnsupportedScheme` (`Load` then falls back to the cookie) |

#### `tokens`

| v0.22 | v0.23 |
|---|---|
| `NewStore(redis, secret)` | `NewStore(redis)` |
| `Commission(ctx, ttl, key, v)` | `Commission(ctx, key, v, ttl)`, also in the `Store` interface: a random token; the key's other sessions keep working |
| `Reset`, `Revoke` on an unknown key | Do nothing; they used to return `ErrTokenNotFound` |
| One session per key | Many; `Reset(key)` updates them all. Call `Revoke(key)` before `Commission` to keep one |

#### `requests`

| v0.22 | v0.23 |
|---|---|
| `AttachLogger(log)` | Compiles as is; `AttachLogger(log, paths...)` names body fields to redact |
| `Log` | Compiles as is; it now writes its own lines, one when a request arrives and one when it's answered, instead of adding fields to the line `api.Success` or `api.Error` wrote |
| `CORS(appEnv, origins...)` | Removed; use `github.com/go-chi/cors` |
| `QueryParams`, `FormData`, `MultipartFormData` | `decode` and `problems` from [web.md](standards/web.md#reading-input), given `r.URL.Query()`, `r.PostForm` (after `r.ParseForm`) or `r.MultipartForm.Value` (after `r.ParseMultipartForm`) |
| `ReadJSON`, `ErrNotJSON` | See `api.ReadJSON` above |
| `IDParam`, `StringParam` | `chi.URLParam` |
| `AddModifier` | Removed; `decode` trims every value, and other changes to input are plain code |

#### `responses`

| v0.22 | v0.23 |
|---|---|
| `ResponseTime`, `TimedResponseWriter`, `ResponseTimeHeader` | Removed; no `X-Response-Time` header. `requests.Log`'s arrival and response lines are timestamped |
| `RequestDuration(reg)` | Removed with its `http_request_duration_seconds` metric; anansi no longer depends on Prometheus |

#### Removed packages

| v0.22 | v0.23 |
|---|---|
| `html.Server(router, folder)` | `http.FileServer` under `/public/` ([web.md](standards/web.md)) |
| `html.SecureCookie(isProd, ck)` | Set `HttpOnly`, and in production `Secure` and `SameSite=Lax`, yourself ([web.md](standards/web.md)); `sessions` does it for its own cookie |
| `html.LockCookie(isProd, ck)` | As above, with `SameSite=Strict` |
| `html.Parse`, `Template` | Templ ([web.md](standards/web.md)) |
| `postgres.Migrate(dir, db, schema, url)` | Your own `config.Migrate` with golang-migrate's `pgx5` driver ([database.md](standards/database.md)) |
| `postgres.ErrIntegrity`, `ErrRestrict`, `ErrNotNull`, `ErrForeignKey`, `ErrDuplicate` | Removed: they matched go-pg's error text. Name the constraint in the migration and map its refusal with `Violates(err, name)` ([database.md](standards/database.md#domain-rules-the-database-enforces)) |
| `webpack.Webpack`, `HTMLpack`, `WebpackOpts` | The stack in [middleware.md](standards/middleware.md). It has no `RequestID`, `RealIP` or `RedirectSlashes` (`Webpack` added all three) |

#### Log fields

| v0.22 | v0.23 |
|---|---|
| `method`, `url`, `remote_address`, `request_headers`, `request` | `req: {method, url, headers, remoteAddress, body?}` |
| `status`, `length`, `response_headers`, `response` | `res: {statusCode, headers, body?}` |
| `error` (a string) | `err: {message, name, stack?, code?, data?}` |
| `id` | `trace_id` |
| Calls to other services: not logged | `axios_req`, `axios_res` |
| Calling service: not logged | `caller_service` |
