# Web pages

Pages are rendered on the server with [Templ](https://templ.guide), and everything
meaningful is in the first response. [HTMX](https://htmx.org) and a little plain
JavaScript only enhance it: steppers, sheets, toasts. Page handlers answer with HTML,
never JSON.

## Where things live

```
components/base.templ           the layout every page renders inside
components/standalone.templ     a bare layout for error pages: needs nothing from the database
internal/web/pages/routes.go    the whole route map
internal/web/pages/home.go      a handler…
internal/web/pages/home.templ   …and its page, side by side
internal/web/pages/render.go    render, ErrorPage, toast
public/                         css/, js/ (htmx.min.js included), images, served as they are
```

Run `templ generate` after editing a `.templ` file and commit the generated `_templ.go`
files, so the app builds without the templ tool. Air runs it before every build in dev:

```toml
# .air.toml
[build]
pre_cmd = ["templ generate"]
cmd = "go build -o ./bin/server ./cmd/server"
bin = "./bin/server"
include_ext = ["go", "templ", "css", "js", "sql"]
exclude_regex = ["_test\\.go", "_templ\\.go"]
```

## A page

A handler gathers everything the page shows into one data struct, then renders it.

```go
// HomeData is everything the home page renders.
type HomeData struct {
	User   *accounts.User // nil when signed out
	Latest []games.Game
}

func HomePage(catalogue *games.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		latest, err := catalogue.Latest(r.Context(), 8)
		if err != nil {
			panic(api.Err{Code: http.StatusInternalServerError, Message: "We couldn't load the games.", Err: err})
		}

		user := api.CallerOf[accounts.User](r.Context()).User
		render(w, r, http.StatusOK, Home(HomeData{User: user, Latest: latest}))
	}
}
```

```templ
templ Home(data HomeData) {
	@components.Base("Home") {
		for _, game := range data.Latest {
			@components.GameCard(game)
		}
	}
}
```

## render, ErrorPage, toast

`internal/web/pages/render.go`, in every app:

```go
// render writes a page only once it has rendered whole: Templ streams into its
// writer, so rendering straight into w would commit a 200 and half a page when a
// template fails.
func render(w http.ResponseWriter, r *http.Request, status int, page templ.Component) {
	var buf bytes.Buffer
	if err := page.Render(r.Context(), &buf); err != nil {
		panic(fmt.Errorf("render page: %w", err))
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// ErrorPage is what api.RecovererHTML shows for a failed request: a toast for an
// HTMX request, a page for anything else. err.Message is shown as is.
func ErrorPage(w http.ResponseWriter, r *http.Request, err api.Err) {
	if r.Header.Get("HX-Request") == "true" {
		toast(w, err.Message)
		w.WriteHeader(err.Code)
		return
	}
	render(w, r, err.Code, Error(ErrorData{Status: err.Code, Message: err.Message}))
}

// toast shows message through toast.js without swapping anything. HTMX fires
// HX-Trigger whatever the status, so a refusal keeps its real 4xx.
func toast(w http.ResponseWriter, message string) {
	payload, _ := json.Marshal(map[string]any{"toast": map[string]string{"message": message}})
	w.Header().Set("HX-Trigger", string(payload))
}
```

Wire `ErrorPage` into the middleware stack with `api.RecovererHTML(env.AppEnv, pages.ErrorPage)`
([middleware.md](middleware.md)). It only calls `ErrorPage` for requests that want HTML
(`Accept: text/html` or `HX-Request: true`); anything else, such as API routes on the same
router, still gets JSON.

## Choices that matter

- **Mobile first.** Every component is designed for the small screen first.
- **Handlers panic `api.Err` for anything they can't recover from.** `RecovererHTML` logs
  it and calls `ErrorPage`. `Message` is what the visitor reads, so write it for them; the
  cause goes in `Err`, which is logged and never shown. Any other panic reaches
  `ErrorPage` with only the status text (500, or 504 when the request's deadline passed).
- **The error page uses the standalone layout.** What failed may be the database the full
  layout needs (the signed-in user, counts in the header); the error page must still
  render. If it panics anyway, the visitor gets the plain answer `Recoverer` would give
  (JSON for an `api.Err`, plain text otherwise) rather than nothing.
- **HTMX doesn't swap error responses.** By default a 4xx or 5xx body is ignored, so an
  HTMX request reports a failure as a toast (`ErrorPage` does this), never as a page.
- **A missing page is a 404 page.** Register it with `router.NotFound(...)`; a handler that
  finds nothing for an id panics `api.Err{Code: http.StatusNotFound, …}`.
- **Forms work without JavaScript.** A form posts, then redirects (303) to the page that
  shows the result, so a reload doesn't post again. HTMX may enhance it; it mustn't be
  required.
- **HTMX is served from `public/js`,** not a CDN: the page works when a CDN is down, and the
  version is the one the app was built and tested with.
- **Static files** are served from `public/` under `/public/` by the standard library, outside
  the logged stack so assets don't fill the logs ([server.md](server.md)):
  `router.With(middleware.Compress(5)).Handle("/public/*", http.StripPrefix("/public/", http.FileServer(http.Dir("public"))))`.
- **Cookies the app sets itself** are `HttpOnly`, and in production `Secure` with
  `SameSite: http.SameSiteLaxMode` (`Strict` for anything that changes state). Session
  cookies come from `sessions.Manager.ToCookie`, which does this already.
- **Signed-in state is in the first response.** Handlers read the user from
  `api.CallerOf` (set by the `api.Receive` middleware); nothing waits for JavaScript to
  find out who's there.

## Tests

Page tests drive the real router with `httptest` over a real database and assert on the
HTML a browser would get: the text a visitor sees, the status, the links that matter.
That's the repeatable form of clicking around ([engineering.md](engineering.md)).
