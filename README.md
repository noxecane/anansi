# anansi

Helper toolkit for building Go web services with [chi](https://github.com/go-chi/chi). Covers server lifecycle, session management, error handling, structured logging, and inter-service communication.

## Install

```sh
go get github.com/noxecane/anansi
```

## Usage

- [Server setup](#1-server-setup)
- [Session management](#2-session-management)
- [Error handling](#3-error-handling)
- [Static files and cookies](#4-static-files-and-cookies)
- [Inter-service requests](#5-inter-service-requests)

---

### 1. Server setup

The typical entrypoint wires together environment loading, logging, middleware, and graceful shutdown.

```go
type AppEnv struct {
    Name        string `envconfig:"APP_NAME"`
    Environment string `envconfig:"APP_ENV"`
    Port        string `envconfig:"PORT"`
}

func main() {
    env := &AppEnv{}
    if err := anansi.LoadEnv(env); err != nil {
        log.Fatal(err)
    }

    logger := anansi.NewLogger(env.Name)
    redis  := redis.NewClient(&redis.Options{Addr: "localhost:6379"})

    tokenStore := tokens.NewStore(redis)
    sessions   := sessions.NewManager(tokenStore, sessions.Config{
        IsProduction:   env.Environment == "production",
        BearerDuration: 24 * time.Hour,
        CookieDuration: 7 * 24 * time.Hour,
    })

    r := chi.NewRouter()
    r.Use(
        middleware.RequestID,
        requests.AttachLogger(logger),
        requests.Log,
        requests.Timeout(30 * time.Second),
        api.Recoverer(env.Environment),
        api.Receive(api.ReceiveConfig[UserSession]{
            Scheme: "Service",
            Keys:   jwt.KeyMap(serviceKeys), // map of service name to 32-byte secret
            User:   sessions.Resolver[UserSession](sessions),
        }),
    )

    r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
        w.Write([]byte("ok"))
    })

    // Graceful shutdown: ctx is cancelled on SIGINT/SIGTERM
    ctx, _ := anansi.WithCancel(context.Background())

    srv := &http.Server{Addr: ":" + env.Port, Handler: r}
    go srv.ListenAndServe()

    <-ctx.Done()
    srv.Shutdown(context.Background())
}
```

---

### 2. Session management

Two pieces work together. `sessions.Manager` keeps user sessions in Redis and hands their tokens out as a cookie or a bearer header. `api.Receive` works out who made each request: a user from their session, another service from its system token, or both when a service acts for a user. Handlers then read the result with `api.CallerOf`.

| Caller | Transport | Backing |
|---|---|---|
| User | `Set-Cookie` header or `Authorization: Bearer <token>` | Redis |
| Service | `Authorization: <Scheme> <token>` | JWE system token, see [System tokens](#system-tokens) |

```go
type UserSession struct {
    UserID uint   `json:"user_id"`
    Role   string `json:"role"`
}

// --- Login: create a session ---
func login(m *sessions.Manager) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        user := authenticateUser(r) // your logic

        sess := UserSession{UserID: user.ID, Role: user.Role}

        // Cookie-based
        token, err := m.NewSession(r.Context(), fmt.Sprint(user.ID), sess)
        m.ToCookie(w, token, "/")

        // Bearer-based (same call, different transport)
        // m.ToAuth(w, token)

        w.WriteHeader(http.StatusNoContent)
    }
}

// --- Routes: require a caller ---
r.With(api.RequireUser[UserSession]).Get("/profile", getProfile)
r.With(api.RequireSystem).Post("/internal/sync", sync)

// --- In a handler: read the caller ---
func getProfile(w http.ResponseWriter, r *http.Request) {
    caller := api.CallerOf[UserSession](r.Context())
    // caller.User is the user; caller.System names the service, if one called
    json.NewEncoder(w).Encode(caller.User)
}

// --- Logout ---
func logout(m *sessions.Manager) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        m.LogoutCookie(r, w)   // or m.LogoutAuth(r)
        w.WriteHeader(http.StatusNoContent)
    }
}
```

#### System tokens

A service calls another with `Authorization: <Scheme> <token>`. The token is a [`jwt`](#jwt) token holding:

```json
{ "service": "booking", "user": { "user_id": 7, "role": "admin" } }
```

`service` is required and must match the token's `kid`, so one service can't pass itself off as another. `user` is optional and is the user the service is acting for. These are the same tokens octonet services send and accept.

`Receive` answers 401 for a system token that is bad or expired, or that names the wrong service. A request with no credentials, or with a session that has ended, simply has no caller; it is `RequireUser` and `RequireSystem` that turn that into a 401.

---

### 3. Error handling

Anansi uses a **panic-based error flow**: handlers panic with `api.Err`, and `api.Recoverer` catches it and writes the HTTP response. This keeps handler code flat.

```go
func createBooking(w http.ResponseWriter, r *http.Request) {
    booking, err := bookingService.Create(r.Context(), req)
    if err != nil {
        panic(api.Err{
            Code:    http.StatusUnprocessableEntity,
            Message: "Could not create booking",
            Err:     err,
        })
    }

    json.NewEncoder(w).Encode(booking)
}
```

---

### 4. Static files and cookies

Serve static assets:

```go
// Registers GET /public/* pointing to ./public/
html.Server(router, "public")
```

Manage cookies directly:

```go
// HttpOnly + Secure in prod, lax SameSite
ck := html.SecureCookie(isProd, &http.Cookie{Name: "pref", Value: "dark"})
http.SetCookie(w, ck)

// Strict SameSite (e.g. for CSRF-sensitive state)
ck = html.LockCookie(isProd, &http.Cookie{Name: "csrf", Value: token})
http.SetCookie(w, ck)
```

---

### 5. Inter-service requests

`ajax.Client` propagates request IDs and authentication across internal service calls.

> **Note:** the headless requests below sign tokens without a `kid` and with whatever data you pass. `api.Receive` won't accept them until `ajax` mints [system tokens](#system-tokens).

```go
client := ajax.NewClient(ajax.Config{
    Service:          "booking-service",
    Secret:           []byte("shared-inter-service-secret!!!"),
    HeadlessScheme:   "Service",
    HeadlessDuration: time.Minute,
})

// Proxy auth from the incoming request
req, err := client.NewRequest(r, http.MethodGet, "http://payments-svc/invoices/42", nil)

// Replace auth with a custom session for the downstream service
type ServiceSession struct{ ServiceName string }
req, err = client.NewHeadlessRequest(r, http.MethodPost, "http://notify-svc/send", ServiceSession{"booking"}, body)

// Originate a new request (no parent HTTP request)
req, err = client.NewBaseRequest(ctx, http.MethodGet, "http://studio-svc/rooms", ServiceSession{"booking"}, nil)

// Parse response
res, _ := http.DefaultClient.Do(req)
if err := ajax.GetErr(res); err != nil {
    return err
}
var invoice Invoice
ajax.GetResponse(res, &invoice)
```

---

## API Reference

### `anansi` (root package)

| Symbol | Signature | Description |
|---|---|---|
| `LoadEnv` | `(env any) error` | Loads `.env` file then maps env vars into `env` using `envconfig` |
| `NewLogger` | `(service string) zerolog.Logger` | Structured zerolog logger with `service` and `host` fields |
| `WithCancel` | `(parent context.Context) (context.Context, context.CancelFunc)` | Like `context.WithCancel` but also cancels on `SIGINT`/`SIGTERM` |
| `SimpleMap` | `(m map[string][]string) map[string]interface{}` | Flattens header/query maps; lowercases keys |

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
| `Recoverer(env string)` | Recovers panics. Writes `api.Err` as JSON. Prints stack trace in `dev`/`test`. Returns 504 on deadline exceeded |
| `Receive[U](ReceiveConfig[U])` | Sets the request's caller. Panics 401 on a bad system token, 500 if `User` fails |
| `RequireUser[U]` | Panics 401 unless the request has a user of type `U` |
| `RequireSystem` | Panics 401 unless another service made the request |

#### Caller

```go
type Caller[U any] struct {
    System string // calling service, from a verified system token
    User   *U     // from the system token or ReceiveConfig.User
}

type ReceiveConfig[U any] struct {
    Scheme string                               // scheme of system tokens
    Keys   jwt.Keys                             // secrets of services allowed to call, by kid
    User   func(*http.Request) (*U, error)      // e.g. sessions.Resolver; nil user means none
}
```

`CallerOf[U](ctx) Caller[U]` reads the caller. `U` must be the type given to `Receive`; any other type reads as no user.

#### Response helpers

| Function | Description |
|---|---|
| `Error(r, w, err)` | Writes `err.Code` JSON response, logs it |

---

### `sessions`

```go
func NewManager(store tokens.Store, config Config) *Manager
```

**Config fields:**

| Field | Default | Description |
|---|---|---|
| `IsProduction` | `false` | Enables `Secure` + `SameSite` on cookies |
| `BearerDuration` | `1h` | TTL for bearer tokens |
| `CookieKey` | `"anansi_session"` | Cookie name |
| `CookieDuration` | `BearerDuration` | TTL for cookie sessions |

**Manager methods:**

| Method | Description |
|---|---|
| `NewSession(ctx, key, v) (string, error)` | Starts a new Redis-backed session for `key`; its other sessions keep working |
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
| `Encode(secret, ttl, v, kid) (string, error)` | Encrypts `v` as a token that expires after `ttl`; `kid` names the secret in the header (`""` for none) |
| `Decode(keys, token, v) (kid string, err error)` | Decrypts with the secret for the token's `kid`, checks expiry, decodes the data into `v` |
| `Key(secret) Keys` | Decode with one secret, whatever the `kid` |
| `KeyMap(map[string][]byte) Keys` | Decode with the secret named by the token's `kid`; a missing or unknown `kid` fails |

**Errors:** `ErrJWTExpired`, `ErrInvalidToken`

---

### `requests`

| Function | Description |
|---|---|
| `ReadBody(r) ([]byte, error)` | Reads body without consuming it (safe to read again) |
| `Timeout(d) Middleware` | Cancels request context after duration `d` |
| `AttachLogger(log) Middleware` | Attaches zerolog logger to request context |
| `Log` | Middleware that enriches the logger with method, URL, headers, JSON body |

---

### `responses`

| Function | Description |
|---|---|
| `Send(w, code, data []byte)` | Writes raw JSON bytes with `Content-Type: application/json` |

---

### `html`

| Function | Description |
|---|---|
| `Server(router, folder)` | Registers `GET /<folder>/*` to serve static files from `./<folder>/` |
| `SecureCookie(isProd, ck)` | Sets `HttpOnly`, `Secure` (prod), `SameSite=Lax` (prod) |
| `LockCookie(isProd, ck)` | Like `SecureCookie` but with `SameSite=Strict` |

---

### `ajax`

Inter-service HTTP client that propagates request IDs and authentication.

```go
func NewClient(conf Config) Client
```

**Config fields:** `Secret []byte`, `Service string`, `HeadlessScheme string`, `HeadlessDuration time.Duration` (default 1m)

**Client methods:**

| Method | Description |
|---|---|
| `NewRequest(r, method, url, body)` | Proxies `X-Request-Id` and `Authorization` from parent request |
| `NewHeadlessRequest(r, method, url, session, body)` | Like `NewRequest` but replaces auth with a fresh JWE token |
| `NewBaseRequest(ctx, method, url, session, body)` | Originates a new request with a generated request ID |
| `GetErr(res) error` | Returns `api.Err` if response status >= 400, else nil |
| `GetResponse(res, v) error` | Decodes response body into `v` |

---

### `postgres`

| Function | Description |
|---|---|
| `Migrate(dir, dbName, schema, url) error` | Runs `golang-migrate` SQL migrations from `dir` (must be absolute path) |

---

### `json`

Drop-in replacement for `encoding/json` using [jsoniter](https://github.com/json-iterator/go) for faster marshaling.

```go
import "github.com/noxecane/anansi/json"

json.Marshal(v)
json.Unmarshal(data, v)
json.NewDecoder(r).Decode(v)
json.NewEncoder(w).Encode(v)
```
