# Web pages

Pages are rendered on the server with [Templ](https://templ.guide), and everything
meaningful is in the first response. [HTMX](https://htmx.org) and a little plain
JavaScript only enhance it: steppers, sheets, toasts.

## Where things live

```
components/base.templ           the layout every page renders inside
components/standalone.templ     a bare layout for error pages: needs nothing from the database
internal/web/pages/routes.go    the whole route map
internal/web/pages/home.go      a handler…
internal/web/pages/home.templ   …and its page, side by side
internal/web/pages/render.go    render, ErrorPage, toast
internal/web/pages/input.go     decode, problems: read query strings and forms into structs, and check them
public/                         css/, js/ (htmx.min.js and toast.js), images, served as they are
```

Run `go tool templ generate` after editing a `.templ` file and commit the generated `_templ.go`
files, so the app builds without the templ tool. templ is pinned in `go.mod` as a tool
([ci.md](ci.md)), so every laptop and CI generate the same files. Air runs it before every
build in dev:

```toml
# .air.toml
[build]
pre_cmd = ["go tool templ generate"]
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

## The route map

`internal/web/pages/routes.go` holds every route, the 404 page included:

```go
// Routes is the whole route map. server.md mounts it inside the middleware stack, so
// every route here, NotFound included, is logged and recovered.
func Routes(router chi.Router, db *bun.DB, rdb *redis.Client) {
	catalogue := games.NewService(db)

	router.Get("/games", GamesPage(catalogue))

	router.NotFound(func(w http.ResponseWriter, r *http.Request) {
		panic(api.Err{Code: http.StatusNotFound, Message: "We couldn't find that page."})
	})
}
```

A missing page panics like any other failure, so `ErrorPage` shows it: a 404 page, or a
toast for an HTMX request.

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

## toast.js

`public/js/toast.js` shows one message at a time at the top of the page. It's shown two
ways: an HTMX response whose `HX-Trigger` carries `toast` (what `toast` above sets), or a
page that loads with `data-toast` on `<body>`, for a full page load with something brief
to say (a form that redirected after a failed payment, say).

```js
(function () {
	var timer;

	function show(message) {
		if (!message) return;

		var el = document.getElementById("toast");
		if (!el) {
			el = document.createElement("div");
			el.id = "toast";
			el.className = "toast";
			el.setAttribute("role", "status");
			document.body.appendChild(el);
		}

		el.textContent = message;
		el.classList.add("show");
		clearTimeout(timer);
		timer = setTimeout(function () {
			el.classList.remove("show");
		}, 4200);
	}

	window.toast = show;

	document.body.addEventListener("toast", function (evt) {
		show(evt.detail && evt.detail.message);
	});

	show(document.body.dataset.toast);
})();
```

Load it in the layout's `<head>` with `defer`, so it runs once `<body>` exists:

```templ
<script src="/public/js/toast.js" defer></script>
```

Its CSS, with your own colours:

```css
.toast { position: fixed; left: 50%; top: 24px; z-index: 120; transform: translate(-50%, -20px); opacity: 0; pointer-events: none; background: #222; color: #fff; padding: 15px 22px; border-radius: 8px; transition: .35s ease; }
.toast.show { opacity: 1; transform: translate(-50%, 0); pointer-events: auto; }
```

- **`role="status"`** has screen readers announce the message without moving focus.
- **The message is set as text,** never HTML, so a message can't inject markup.

## Reading input

Every page reads a query string or a form in two steps. `decode` fills a struct from the
values by its `json` tags, converting text to each field's type (`"2"` becomes `2`). Then
`problems` runs the struct's `Validate` method, which states its rules and the messages a
visitor reads, with [ozzo-validation](https://github.com/go-ozzo/ozzo-validation).

```sh
go get github.com/go-viper/mapstructure/v2 github.com/go-ozzo/ozzo-validation/v4
```

`internal/web/pages/input.go`, in every app:

```go
// decode fills v from query or form values by v's json tags, converting text to each
// field's type and trimming spaces. Fields with no value keep what v already held, so
// set defaults before decoding. A value that won't convert is a 400: query strings and
// forms come from the app's own links and pages.
func decode(values url.Values, v any) {
	flat := make(map[string]any, len(values))
	for key, vals := range values {
		trimmed := make([]string, len(vals)) // a copy: r.PostFormValue still sees what was sent
		for i, val := range vals {
			trimmed[i] = strings.TrimSpace(val)
		}
		if len(trimmed) == 1 {
			flat[key] = trimmed[0]
		} else {
			flat[key] = trimmed
		}
	}

	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result:           v,
		TagName:          "json",
		WeaklyTypedInput: true,
	})
	if err != nil {
		panic(err)
	}
	if err := decoder.Decode(flat); err != nil {
		panic(api.Err{Code: http.StatusBadRequest, Message: "Some of that didn't make sense to us.", Err: err})
	}
}

// problems runs v's rules and returns a message per field that breaks one, or nil.
func problems(v validation.Validatable) map[string]string {
	err := v.Validate()
	if err == nil {
		return nil
	}

	var fields validation.Errors
	if !errors.As(err, &fields) {
		panic(err) // a rule that couldn't run, not a visitor's mistake
	}
	messages := make(map[string]string, len(fields))
	for field, err := range fields {
		messages[field] = err.Error()
	}
	return messages
}
```

A query string. One that breaks a rule is a 400; `ErrorPage` shows only its `Message`, and
the field messages in `Data` go to the log:

```go
// GamesQuery is what the games list accepts: /games?q=chess&page=2&sort=new
type GamesQuery struct {
	Term string `json:"q"`
	Page int    `json:"page"`
	Sort string `json:"sort"`
}

func (q GamesQuery) Validate() error {
	return validation.ValidateStruct(&q,
		validation.Field(&q.Page,
			validation.Required.Error("Pages start at 1."), // Min skips 0, see below
			validation.Min(1).Error("Pages start at 1."),
		),
		validation.Field(&q.Sort, validation.In("new", "top").Error("Sort by new or top.")),
	)
}

func GamesPage(catalogue *games.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := GamesQuery{Page: 1, Sort: "new"}
		decode(r.URL.Query(), &query)
		if errs := problems(query); errs != nil {
			panic(api.Err{Code: http.StatusBadRequest, Message: "That search didn't make sense.", Data: errs})
		}

		found, err := catalogue.Search(r.Context(), query.Term, query.Sort, query.Page)
		if err != nil {
			panic(api.Err{Code: http.StatusInternalServerError, Message: "We couldn't load the games.", Err: err})
		}
		render(w, r, http.StatusOK, Games(GamesData{Query: query, Games: found}))
	}
}
```

A form posts the ordinary way, and either comes back with what's wrong or redirects to the
result:

```go
// SignupForm is what the sign-up form posts.
type SignupForm struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

func (f SignupForm) Validate() error {
	return validation.ValidateStruct(&f,
		validation.Field(&f.Email,
			validation.Required.Error("Enter the email address you'll sign in with."),
			is.EmailFormat.Error("That doesn't look like an email address."),
		),
		validation.Field(&f.Name, validation.Required.Error("Enter the name other players will see.")),
	)
}

// SignupData is what the sign-up page shows: what was typed, and what's wrong with it.
type SignupData struct {
	SignupForm
	Errors map[string]string // field → message for the visitor
}

// Error is one field's message, or "".
func (d SignupData) Error(field string) string {
	return d.Errors[field]
}

func Signup(people *accounts.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			panic(api.Err{Code: http.StatusBadRequest, Message: "We couldn't read that form.", Err: err})
		}
		var data SignupData
		decode(r.PostForm, &data.SignupForm)

		if data.Errors = problems(data.SignupForm); data.Errors != nil {
			render(w, r, http.StatusUnprocessableEntity, SignupPage(data))
			return
		}

		err := people.Create(r.Context(), data.Email, data.Name)
		if errors.Is(err, accounts.ErrEmailTaken) {
			data.Errors = map[string]string{"email": "That email already has an account. Sign in instead."}
			render(w, r, http.StatusUnprocessableEntity, SignupPage(data))
			return
		}
		if err != nil {
			panic(api.Err{Code: http.StatusInternalServerError, Message: "We couldn't create your account.", Err: err})
		}

		http.Redirect(w, r, "/welcome", http.StatusSeeOther)
	}
}
```

Each field shows what was typed and its own message, tied to the input so a screen reader
reads them together:

```templ
templ emailField(data SignupData) {
	<label for="signup_email">Email</label>
	<input
		id="signup_email"
		name="email"
		type="email"
		value={ data.Email }
		required
		if data.Error("email") != "" {
			aria-invalid="true"
			aria-describedby="signup_email_err"
		}
	/>
	if data.Error("email") != "" {
		<p id="signup_email_err" class="field-error">{ data.Error("email") }</p>
	}
}
```

- **One struct, one `Validate`, every problem at once.** The rules and their messages sit
  together, and `ValidateStruct` reports every field that's wrong, so a visitor fixes the
  form once. Its messages are keyed by the fields' `json` tags, the same names the form uses.
- **Messages are written for the visitor,** on every rule with `.Error(...)`. ozzo's
  defaults ("must be a valid email address") are for developers.
- **Most rules skip empty values.** `Min`, `In`, `Length`, `is.EmailFormat` and the like
  pass `0` and `""`, so `Min(1)` alone lets `page=0` through. Pair them with `Required`
  when zero or empty is wrong.
- **Every value is trimmed,** so a phone keyboard's trailing space doesn't fail a check.
  `decode` trims a copy, so read a password with `r.PostFormValue`, which returns it as
  sent.
- **A refused form is the same page with 422,** keeping what was typed.
- **The server always checks.** `required`, `type="email"` and `pattern` save a round trip,
  but a request can skip them.
- **A form that can be refused field by field posts without HTMX.** By default HTMX
  doesn't swap a 4xx body, so the visitor would see nothing. An HTMX action (a quantity
  stepper, a like button) refuses by panicking `api.Err` with the status and a message,
  and `ErrorPage` shows it as a toast.
- **Domain refusals become field messages.** The system package returns its own error
  (`accounts.ErrEmailTaken`, see [database.md](database.md)); the page decides what the
  visitor reads.
- **JSON endpoints, when an app has one,** decode with `json.NewDecoder(r.Body).Decode(&v)`
  and validate with the same `problems`. Input that can't be decoded panics `api.Err` with
  400; input that breaks a rule panics `api.Err` with 422 and the messages in `Data`.

## Choices that matter

- **Mobile first.** Every component is designed for the small screen first.
- **Customer-facing copy is never invented.** It comes from the owner.
- **Handlers panic `api.Err` for anything they can't recover from.** `RecovererHTML` logs
  it and calls `ErrorPage`. `Message` is what the visitor reads, so write it for them; the
  cause goes in `Err`, which is logged and never shown. Any other panic reaches
  `ErrorPage` with only the status text (500, or 504 when the request's deadline passed).
- **The error page renders whatever has failed.** Every panic reaches it, an `api.Err` of
  any status included, 404s too. It's often shown because something broke, and
  that may be the database, Redis or a component the full layout needs (the signed-in
  user, counts in the header). So it depends on none of them: the standalone layout, no
  queries, no lookups. If it panics anyway, the visitor gets the plain answer `Recoverer`
  would give (JSON for an `api.Err`, plain text otherwise) rather than nothing.
- **HTMX doesn't swap error responses.** By default a 4xx or 5xx body is ignored, so an
  HTMX request reports a failure as a toast (`ErrorPage` does this), never as a page.
- **A missing page is a 404 page.** `routes.go` registers it with `router.NotFound`; a
  handler that finds nothing for an id panics `api.Err{Code: http.StatusNotFound, …}` too.
- **Forms are good without JavaScript.** A form posts, then redirects (303) to the page that
  shows the result, so a reload doesn't post again. JavaScript may add what only it can
  (autocomplete, say), but not validation: the server checks, and HTML's own attributes
  are courtesy enough.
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
