# anansi

Helpers for building Go web services with [chi](https://github.com/go-chi/chi): user sessions, knowing who made a request, errors as responses, logs that keep secrets out and ship to Loki, and calls between services. Logs and service tokens match [octonet](https://github.com/noxecane/octonet)'s, so Go and Node services read each other's tokens and one Loki search covers both.

## Install

```sh
go get github.com/noxecane/anansi
```

Upgrading from v0.22? [CHANGELOG.md](CHANGELOG.md) maps every removed or changed API to its replacement.

## Starting a new app

Read [`standards/`](standards/README.md) first. It says how our apps are built, with snippets to copy: the stack and code rules, `main.go`, the middleware stack, server-rendered pages, the database. This README says what anansi's packages do; the standards say how an app puts them together.

Go modules ship `standards/` with anansi, so an app's agent finds it at `$(go list -m -f '{{.Dir}}' github.com/noxecane/anansi)/standards`.

## By use case

- [Start a server](#start-a-server)
- [Sign users in](#sign-users-in)
- [Render pages](#render-pages)
- [Handle errors](#handle-errors)
- [Log](#log)
- [Call another service](#call-another-service)

---

### Start a server

The whole `main.go`, from config to graceful shutdown, is in [standards/server.md](standards/server.md). From anansi it takes `anansi.NewLogger` (stdout, and Loki) and the middleware every app uses, in this order ([standards/middleware.md](standards/middleware.md) says why):

```go
router.Use(
    middleware.ClientIPFromHeader("Do-Connecting-Ip"), // your proxy's client IP header
    requests.AttachLogger(log, "password"),            // body fields to redact in logs
    requests.Log,
    middleware.Timeout(15*time.Second),
    api.RecovererHTML(env.AppEnv, pages.ErrorPage),    // api.Recoverer for an API-only app
    api.Receive(api.ReceiveConfig[accounts.User]{
        User: sessions.Resolver[accounts.User](sessionManager),
    }),
    middleware.Compress(5),
)
```

---

### Sign users in

Two pieces work together. `sessions.Manager` keeps user sessions in Redis and hands their tokens out as a cookie or a bearer header. `api.Receive` works out who made each request: a user from their session, another service from its service token, or both when a service acts for a user. Handlers then read the result with `api.CallerOf`.

| Caller | Transport | Backing |
|---|---|---|
| User | `Set-Cookie` header or `Authorization: Bearer <token>` | Redis |
| Service | `Authorization: <Scheme> <token>` | JWE service token, see [Service tokens](#service-tokens) |

A user can be signed in on several devices at once: each sign-in gets its own session, and signing out on one leaves the others alone.

```go
type User struct {
    ID   uint   `json:"id"`
    Role string `json:"role"`
}

// --- Sign in: start a session ---
func signIn(m *sessions.Manager) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        user := authenticate(r) // your logic

        token, err := m.NewSession(r.Context(), fmt.Sprint(user.ID), User{ID: user.ID, Role: user.Role})
        if err != nil {
            panic(err)
        }
        m.ToCookie(w, token, "/") // or m.ToAuth(w, token) for a bearer token

        http.Redirect(w, r, "/", http.StatusSeeOther)
    }
}

// --- Routes: require a caller ---
r.With(api.RequireUser[User]).Get("/account", accountPage)
r.With(api.RequireService).Post("/internal/sync", sync)

// --- In a handler: read the caller ---
func accountPage(w http.ResponseWriter, r *http.Request) {
    caller := api.CallerOf[User](r.Context())
    // caller.User is the user; caller.Service names the service, if one called
}

// --- Sign out ---
func signOut(m *sessions.Manager) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        m.LogoutCookie(r, w) // or m.LogoutAuth(r)
        http.Redirect(w, r, "/", http.StatusSeeOther)
    }
}
```

To sign a user out everywhere, or update every session after their role changes, use the store directly: `tokens.Store.Revoke(ctx, key)` and `Reset(ctx, key, v)` (see [`tokens`](#tokens)).

#### Service tokens

A service calls another with `Authorization: <Scheme> <token>`. The token is a [`jwt`](#jwt) token holding:

```json
{ "service": "booking", "user": { "id": 7, "role": "admin" } }
```

`service` is required and must match the token's `kid`, so one service can't pass itself off as another. `user` is optional and is the user the service is acting for. These are the same tokens octonet services send and accept. Leave `Scheme` out of `ReceiveConfig` when no other service calls yours.

`Receive` answers 401 for a service token that is bad or expired, or that names the wrong service. A request with no credentials, or with a session that has ended, simply has no caller; it is `RequireUser` and `RequireService` that turn that into a 401.

---

### Render pages

Pages are rendered on the server with Templ and enhanced with HTMX; the full setup, with the `render` helper, error page, toasts, static files and cookies, is in [standards/web.md](standards/web.md). From anansi it takes `api.RecovererHTML(env, page)`, so page handlers panic `api.Err` like API handlers (see [Handle errors](#handle-errors)). Session cookies from `sessions.Manager.ToCookie` are `HttpOnly`, and `Secure` and `SameSite=Lax` in production.

---

### Handle errors

Handlers **panic** with `api.Err`, and `api.Recoverer` catches it and writes the response. Errors become responses in one place, and handler code stays flat.

```go
func createBooking(w http.ResponseWriter, r *http.Request) {
    booking, err := bookingService.Create(r.Context(), req)
    if err != nil {
        panic(api.Err{
            Code:    http.StatusUnprocessableEntity,
            Message: "Could not create booking", // shown to the caller
            Err:     err,                        // logged, never shown
        })
    }

    json.NewEncoder(w).Encode(booking)
}
```

Any other panic is logged with its stack and answered with a plain 500 (504 when the request's deadline passed). Apps that render pages use `api.RecovererHTML(env, page)` instead: browsers and HTMX requests get your error page, and API calls on the same router still get JSON.

```go
router.Use(api.RecovererHTML(env.AppEnv, func(w http.ResponseWriter, r *http.Request, err api.Err) {
    render(w, r, err.Code, pages.Error(err.Message)) // render buffers, then writes
}))
```

---

### Log

`requests.Log` writes a line when a request arrives and one when it's answered, with the request and response (JSON bodies included); errors, outgoing calls and the calling service are logged too. Every line of a request carries its `trace_id`, continued from the caller's `traceparent` header when it sent one. The fields match octonet's, and credentials and the body fields you name are kept out (see [`logs`](#logs)).

```go
// stdout, plus Loki when LOKI_URL is set
shipper := loki.New(loki.Config{URL: env.LokiURL, Labels: map[string]string{"service": env.Name}})
log := anansi.NewLogger(env.Name, shipper)
// before exit: shipper.Close(ctx) with a fresh timeout, so the last lines reach Loki (standards/server.md)

router.Use(requests.AttachLogger(log, "password", "card.number"), requests.Log)

// in a handler, add your own lines to the request's logger
zerolog.Ctx(r.Context()).Info().Str("booking", id).Msg("booked")

// in a job, outside any request: one trace per run
ctx = logs.Start(ctx, log.With().Str("job", "nightly-sync").Logger(), "", "password")
```

---

### Call another service

`ajax.Client` is an `http.Client` for calling your other services. Every request it sends carries a fresh [service token](#service-tokens) naming this service and the user it acts for: the user of the request being handled, taken from the context `api.Receive` set. A user's own session token never leaves the service it was issued to. Each request also carries a `traceparent` continuing the trace of the work making it, so the receiver's lines share its `trace_id`.

```go
client := ajax.NewClient(ajax.Config{
    Service: "booking",              // the name receivers know this service's key by
    Scheme:  "Service",
    Key:     bookingKey,             // 32 bytes
})

// In a handler: acts for the request's user. Pass the request's context.
req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://payments/invoices/42", nil)
res, err := client.Do(req)

// In a job, or for someone else: act for a given user (nil for none)
res, err = client.For(&User{ID: 7}).Do(req)

// Read the response
if err := ajax.GetErr(res); err != nil {
    return err
}
var invoice Invoice
ajax.GetResponse(res, &invoice)
```

Use a plain `http.Client` for third-party APIs, so they never see a service token. The client refuses redirects to another host for the same reason.

---

## API Reference

### `anansi` (root package)

| Symbol | Signature | Description |
|---|---|---|
| `NewLogger` | `(service string, extra ...io.Writer) zerolog.Logger` | Structured zerolog logger with `service` and `host` fields, writing to stdout and any `extra` writers (e.g. a `loki.Writer`) |

---

### `api`

Panic-based HTTP handlers. `api.Recoverer` must be in the middleware chain to handle panics.

#### Error type

```go
type Err struct {
    Code    int         // HTTP status code
    Message string      // Human-readable message (JSON: "message")
    Data    interface{} // Structured detail, e.g. validation errors (JSON: "data")
    Err     error       // Wrapped cause, not serialised
}
```

#### Middleware

| Function | Description |
|---|---|
| `Recoverer(env string)` | Recovers panics. Writes `api.Err` as JSON. Logs the stack of other panics (and prints it to stderr in `dev`/`test`), answering a plain-text 500, or 504 on deadline exceeded |
| `RecovererHTML(env, page ErrorPage)` | `Recoverer` for apps that render pages: a request with `Accept: text/html` or `HX-Request: true` gets `page(w, r, err)` instead. Unexpected panics reach `page` as an `Err` whose `Message` is only the status text. If `page` panics, `Recoverer`'s answer is sent, so render into a buffer before writing |
| `Receive[U](ReceiveConfig[U])` | Sets the request's caller. Panics 401 on a bad service token, 500 if `User` fails |
| `RequireUser[U]` | Panics 401 unless the request has a user of type `U` |
| `RequireService` | Panics 401 unless another service made the request |

#### Caller

```go
type Caller[U any] struct {
    Service string // calling service, from a verified service token
    User    *U     // from the service token or ReceiveConfig.User
}

type ReceiveConfig[U any] struct {
    Scheme string                               // scheme of service tokens
    Keys   jwt.Keys                             // secrets of services allowed to call, by kid
    User   func(*http.Request) (*U, error)      // e.g. sessions.Resolver; nil user means none
}
```

`CallerOf[U](ctx) Caller[U]` reads the caller. `U` must be the type given to `Receive`; any other type reads as no user.

#### Response helpers

| Function | Description |
|---|---|
| `Error(r, w, err)` | Writes `err` as JSON with status `err.Code`, and logs it at error |

---

### `sessions`

```go
func NewManager(store tokens.Store, config Config) *Manager
```

**Config fields:**

| Field | Default | Description |
|---|---|---|
| `IsProduction` | `false` | Enables `Secure` + `SameSite` on cookies |
| `BearerDuration` | `1h` | Lifetime a session gets each time it's read from a bearer header |
| `CookieKey` | `"anansi_session"` | Cookie name |
| `CookieDuration` | `BearerDuration` | Lifetime of a new session, and what it gets each time it's read from a cookie |

**Manager methods:**

| Method | Description |
|---|---|
| `NewSession(ctx, key, v) (string, error)` | Starts a new Redis-backed session for `key`, lasting `CookieDuration`; its other sessions keep working |
| `ToCookie(w, token, path)` | Writes token to a secure cookie |
| `ToAuth(w, token)` | Writes token to the `Authorization` header as a bearer token |
| `FromCookie(r, v) error` | Reads + extends cookie session |
| `FromAuth(r, v) error` | Reads + extends bearer session |
| `Load(r, v) error` | Tries auth header, falls back to cookie |
| `LogoutCookie(r, w) error` | Ends cookie session, clears cookie |
| `LogoutAuth(r) error` | Ends bearer session |

`Resolver[U](m)` turns the manager into `ReceiveConfig.User`. A request with no usable session (none sent, wrong scheme, or ended) has no user; only failures such as Redis being unreachable are errors.

**Errors:** `ErrEmptyHeader`, `ErrHeaderFormat`, `ErrUnsupportedScheme`, `ErrEmptyAuthCookie`

---

### `tokens`

Session store on Redis 6.2 or newer. Every session gets a fresh token (32 random bytes as 64 hex characters), and a key such as a user ID can have many live sessions at once, one per sign-in. Besides each token, the store keeps a set of the key's live tokens under `anansi:session:<key>`.

```go
func NewStore(r *redis.Client) Store
```

**Store interface:**

| Method | Description |
|---|---|
| `Commission(ctx, key, v, ttl) (string, error)` | Starts a new session for `key` holding `v`; the key's other sessions keep working |
| `Peek(ctx, token, v) error` | Reads the session's data without changing its lifetime |
| `Extend(ctx, token, ttl, v) error` | Reads the data and gives the session a new lifetime of `ttl` from now |
| `Reset(ctx, key, v) error` | Replaces the data of every live session of `key`, keeping their lifetimes; no-op if none |
| `Decommission(ctx, token, v) error` | Reads the data and ends that one session |
| `Revoke(ctx, key) error` | Ends every session of `key` ("sign out everywhere"); no-op if none |

For one session per key, call `Revoke` before `Commission`.

**Error:** `ErrTokenNotFound` (from `Peek`, `Extend` and `Decommission`)

---

### `jwt`

Encrypted JWT (JWE, `dir` + A256GCM) in the same format as octonet's `jwt`, so Go and Node services read each other's tokens. Secrets are 32 bytes.

| Function | Description |
|---|---|
| `Encode(secret, ttl, v, kid) (string, error)` | Encrypts `v` as a token that expires after `ttl` (rounded up to whole seconds); `kid` names the secret in the header (`""` for none) |
| `Decode(keys, token, v) (kid string, err error)` | Decrypts with the secret for the token's `kid`, checks expiry, decodes the data into `v` |
| `Key(secret) Keys` | Decode with one secret, whatever the `kid` |
| `KeyMap(map[string][]byte) Keys` | Decode with the secret named by the token's `kid`; a missing or unknown `kid` fails |

**Errors:** `ErrJWTExpired`, `ErrInvalidToken`

---

### `requests`

| Function | Description |
|---|---|
| `ReadBody(r) ([]byte, error)` | Reads body without consuming it (safe to read again) |
| `Timeout(d)` | Middleware that cancels the request's context after `d`, without writing a response |
| `AttachLogger(log, paths...)` | Middleware that gives each request a copy of `log` with `trace_id`, and the body paths its lines redact (e.g. `"password"`, `"card.number"`, matched at any depth). The trace continues the `traceparent` header when it's valid; see `logs.Start` |
| `Log` | Logs `req` when a request arrives, and `req` with `res` when it's answered, at info. Place after `AttachLogger` and a chi `ClientIPFrom*` middleware, before `Recoverer` |

---

### `logs`

The log fields Go and Node services share, in octonet's shapes, so one Loki search follows a request across both. Everything else on a line (`level`, `message`, `time`, `service`, `host`) is zerolog's own.

| Field | Written by | Shape |
|---|---|---|
| `req` | `requests.Log` | `{method, url, headers, remoteAddress, body?}` |
| `res` | `requests.Log` | `{statusCode, headers, body?}` |
| `axios_req`, `axios_res` | `ajax.Client`, one line per call (error for 400+) | `{method, url, headers, data?}`, `{statusCode, headers, body?}` |
| `err` | `api.Error`, `api.Recoverer`, `ajax.Client` | `{message, name, stack?, code?, data?}` |
| `caller_service` | `api.Receive` | the calling service, on every later line of the request |
| `trace_id` | `logs.Start` (via `AttachLogger`) | 32 hex characters, the W3C trace id; on every line of a request or job |

Bodies are logged when JSON. Secrets are kept out:

- body fields at the paths given to `AttachLogger` (and `err.data`) become `[REDACTED]`;
- `Authorization`, `Proxy-Authorization`, `Cookie` and `Set-Cookie` values, and every query value, become fingerprints like `Bearer [REDACTED sha256:3f9a1c2e]`: the first 8 hex characters of their SHA-256, the same as octonet's, so you can tell whether two requests used the same token without seeing it.

Search `[REDACTED` to find every redaction.

**Traces.** `logs.Start(ctx, log, traceparent, paths...)` begins a unit of work: it continues `traceparent`'s trace when it's a valid W3C `traceparent` (version `00`, lower-case hex, non-zero ids), otherwise starts a new one, and attaches `log` with `trace_id` to the context. `AttachLogger` calls it with the request's header; a job calls it with `""`, so each run gets its own trace. `logs.TraceID(ctx)` reads the id (`""` outside one), and `logs.Traceparent(ctx)` is what to send with an outgoing call: the same trace with a new span id, as octonet does (`ajax.Client` sends it for you). `logs.With(ctx, log, paths...)` attaches a logger without starting a trace.

The helpers that build the fields (`Fingerprint`, `Headers`, `URL`, `IsJSON`, `JSON`, `Value`, `Request`, `Response`, `Outgoing`, `Err`, and `Paths` to read the context's redaction paths) are exported for your own fields.

---

### `loki`

Ships log lines to [Grafana Loki](https://grafana.com/docs/loki/latest/) the way octonet does, so Go and Node lines land in the same streams.

```go
func New(config Config) *Writer
```

**Config fields:** `URL` (when empty, `New` returns a nil `Writer` that ships nothing and is safe to use, so `os.Getenv("LOKI_URL")` can be passed as is), `Labels map[string]string`, `BatchSize` (100), `Interval` (1s), `MaxQueue` (10,000), `Timeout` (5s)

- `Writer` is a `zerolog.LevelWriter`: give it to `anansi.NewLogger(service, w)` or `zerolog.MultiLevelWriter`. Each line goes to `<URL>/loki/api/v1/push` as is, in a stream labelled with `Labels` plus `level` (`info`, `error`, …), so `{service="billing", level="error"}` works for Go and Node alike.
- Lines are sent in the background, a batch at a time: when `BatchSize` lines are waiting, and every `Interval`. Writing never waits for Loki.
- When Loki is unreachable a batch is dropped, not retried, and the oldest lines go past `MaxQueue`. One line on stderr says shipping stopped, one says it's back. Stdout gets every line regardless.
- `Flush(ctx)` sends everything written so far; `Close(ctx)` does that and stops. Call `Close` before the app exits.

Keep labels few and fixed (`service`, maybe `env`): Loki indexes every distinct value, so ids belong in the line, where `| json` still filters on them.

---

### `responses`

| Function | Description |
|---|---|
| `Send(w, code, data []byte)` | Writes raw JSON bytes with `Content-Type: application/json; charset=utf-8` and `X-Content-Type-Options: nosniff` |

---

### `ajax`

HTTP client for calling other services with [service tokens](#service-tokens).

```go
func NewClient(config Config) *Client
```

**Config fields:** `Service string` (sent in the token and used as its `kid`), `Scheme string`, `Key []byte` (32 bytes), `Duration time.Duration` (token lifetime, default 10s; each request gets a fresh token, so it only has to outlast transit and clock skew). `NewClient` panics if `Service`, `Scheme` or `Key` is empty.

| Function | Description |
|---|---|
| `Client` | Embeds `http.Client`: `Do`, `Get`, `Post`, `Timeout` work as usual. Signs every request, same-host redirects included |
| `client.For(user) *Client` | A client acting for `user` whatever the context says; `nil` for no user. `client` is unchanged |
| `GetErr(res) error` | Returns the body as an `api.Err` if response status >= 400 (or the decode error if it isn't one), else nil |
| `GetResponse(res, v) error` | Decodes response body into `v` |

---

### `json`

`Marshal`, `Unmarshal`, `MarshalIndent`, `NewDecoder` and `NewEncoder` from [jsoniter](https://github.com/json-iterator/go)'s `encoding/json`-compatible config, for faster marshaling.

```go
import "github.com/noxecane/anansi/json"

json.Marshal(v)
json.Unmarshal(data, v)
json.NewDecoder(r).Decode(v)
json.NewEncoder(w).Encode(v)
```
