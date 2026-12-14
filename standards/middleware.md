# Middleware

Every request to the app's pages passes through the same middleware, in this order, before any
route. `/health` and static files are mounted outside it, so they don't fill the logs
([server.md](server.md)).

```go
// stack is every app's middleware, in order (see below for why).
func stack(router chi.Router, env config.Env, log zerolog.Logger, sessionManager *sessions.Manager) {
	router.Use(
		middleware.ClientIPFromHeader("Do-Connecting-Ip"),
		requests.AttachLogger(log, "password", "token"), // plus your own secret body fields
		requests.Log,
		middleware.Timeout(15*time.Second),
		api.RecovererHTML(env.AppEnv, pages.ErrorPage), // api.Recoverer for an API-only app
		api.Receive(api.ReceiveConfig[accounts.User]{
			User: sessions.Resolver[accounts.User](sessionManager),
		}),
		middleware.Compress(5),
	)
}
```

`middleware` is `github.com/go-chi/chi/v5/middleware`; `requests`, `api` and `sessions` are
anansi's.

## Why this order

1. **Client IP first**, so every log line has the visitor's address, not the proxy's.
2. **AttachLogger, then Log**: a logger on the request, with the paths to redact, then a
   line when the request arrives and one when it's answered.
3. **Timeout under the logger**, so the deadline covers recovering, looking up the user
   and the handlers, and the logged response carries the timeout's status.
4. **Recoverer under Timeout**, so a panic is logged with the request it happened in, and
   Recoverer sees the deadline: a handler that panics after it gets a 504 error page. With
   Recoverer above Timeout, chi has already sent 504 by the time Recoverer runs, and the
   visitor gets a 504 status with a 500 body. Recoverer sits over everything that can
   panic, `Receive` included.
5. **Receive** sets the caller: the signed-in user from their session cookie or bearer
   token. Handlers read it with `api.CallerOf[accounts.User](r.Context())`, and routes that
   need one use `api.RequireUser[accounts.User]`.
6. **Compress last**: it only wraps what the handlers write.

## Choices that matter

- **Client IP on DigitalOcean App Platform comes from `do-connecting-ip`.** App Platform sets
  it to the visitor's IP; `X-Forwarded-For` there holds DigitalOcean's ingress. Read the IP
  with `middleware.GetClientIP(r.Context())`, never `r.RemoteAddr`. Don't use chi's
  `RealIP`: it's deprecated, and any client can spoof it. Elsewhere, pick the `ClientIPFrom*` variant that
  matches the proxies in front of you, and check it once: request from a known IP and
  confirm the logged `remoteAddress`.
- **Name your secret body fields.** `AttachLogger`'s paths are replaced with `[REDACTED]`
  in every logged JSON body, request and response, at any depth. The `Authorization`,
  `Proxy-Authorization`, `Cookie` and `Set-Cookie` headers and every query value are
  fingerprinted without being named; body fields are only redacted if named here.
- **No sign-in yet, no `Receive`.** `Receive` needs a user type and a sessions manager. An
  app without sign-in leaves both out, and adds them with its first signed-in page.
- **Service tokens only when other services call you.** With no `Scheme` in
  `ReceiveConfig`, `Receive` reads users only. A service that takes calls from others adds
  `Scheme` and `Keys` (see anansi's README, Service tokens).
- **Past the deadline, a handler panics a 504; it doesn't return quietly.** chi's `Timeout`
  only sets status 504, and only if nothing was written yet; it writes no body. A handler
  that sees `ctx.Err()` and returns leaves the visitor an empty 504. Panic
  `api.Err{Code: http.StatusGatewayTimeout, Message: "That took too long. Try again."}`
  instead, and Recoverer answers with the error page (or JSON); give it a `Message`, since
  the page and toast show it as is. A handler that never checks `ctx.Err()` still ends in chi's empty 504.
- **Compress needs a `Content-Type`.** It skips responses without one; the page `render`
  sets it (web.md).
