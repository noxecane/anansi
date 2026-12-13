# Engineering

The rules every app follows. What an app *does* lives in its own docs; this is how any of
it gets written.

> **North star.** The server is the source of truth. Pages are rendered on the server in
> the first response, and interactions are HTTP requests that return HTML. No hydration,
> no client-side state, no JavaScript framework.

## Stack

| Layer | Choice |
|---|---|
| Language | Go |
| Router | [chi](https://github.com/go-chi/chi) |
| Helpers | anansi: sessions, callers, errors, logs, Loki, service tokens |
| Database | PostgreSQL, via [Bun](https://bun.uptrace.dev) on pgx |
| Migrations | plain SQL files, run at boot by [golang-migrate](https://github.com/golang-migrate/migrate) |
| Templates | [Templ](https://templ.guide) (compiles to Go) |
| Interactivity | [HTMX](https://htmx.org), plus a little plain JavaScript |
| Sessions and short-lived state | Redis |
| Logs | stdout and Grafana Loki (`loki`) |
| Dev reload | [Air](https://github.com/air-verse/air), running `templ generate` before each build |

## Layout

```
cmd/server/main.go        boot: config, database, Redis, services, router (server.md)
internal/config/          the Env struct, database and Redis setup
internal/<system>/        one package per system: its types and Postgres code together
internal/web/pages/       HTML handlers and their .templ pages; routes.go is the route map
components/               shared Templ markup: layout, header, footer, cards
public/                   CSS, JS, images, served as they are
sql/                      migrations
sandbox/                  scratch work, kept out of git
```

## Code rules

- **One package per system, not per layer.** `internal/accounts/` holds the account's
  types and its Postgres code side by side, so everything about a system is in one place.
  Don't split it into `domain/` and `store/` packages.
- **Concrete types until something forces otherwise.** An interface claims the
  implementation doesn't matter to the caller; with one implementation that's false, and
  it only adds indirection. Write one when a second real implementation exists, or when
  a consumer wants to name the narrow thing it depends on. Never for mocking: tests use
  the real thing.
- **Flat structs, explicit joins.** No ORM relations. Joined fields come back as column
  aliases on a single-level struct.
- **`internal/` for application code.** Nothing in an app is a library.
- **Handlers panic, middleware recovers.** A handler that can't go on panics an
  `api.Err`; `api.Recoverer` (or `RecovererHTML` for pages) turns it into the response.
  Errors become responses in one place, not at every call site.

## Tests

- **Never mock the database.** Database tests run against a real Postgres (and Redis).
  Mocks drift from production. Tests skip cleanly when no database is configured, so a
  fresh clone still builds.
- **Handler tests use `httptest` against the real router and a real database**, asserting
  on the HTML a browser would get. It's the repeatable form of clicking around.
- **Only genuinely external services are faked**, and only at the HTTP boundary: payment
  gateways, email, sign-in providers. Point the client at an `httptest` server, so the
  app's own client code still runs. Fake the wire, never the app's own interfaces.
- **Tests own their fixtures** and clean them up. A test that depends on sample data breaks
  when the sample changes. Clean up only what the test made; never flush a shared database.
- **Test depth matches the stakes:** exhaustive on money and anything irreversible,
  representative elsewhere.

## Comments

Before writing a comment, ask what it's for. A comment earns its place when it says what
the code can't: a constraint, a consequence, a reason someone would otherwise undo the
line. It doesn't earn it by narrating the next line, recording where code came from, or
restating a design document. If a rule lives in a doc, point at the doc once.

The same test applies to commit messages and reports: say what a reader needs and can't
infer.

## Working practice

- **Design before implementation.** A system is designed and agreed in the app's
  `docs/designs/` before it's built, so a change can be reviewed against a document instead
  of reverse-engineered from code.
- **Commits are grouped by the problem solved**, not by layer: schema, service, handler
  and tests together. Subject in the imperative, about fifty characters; the body explains
  the problem, not the diff.
- **Customer-facing copy is never invented.** It comes from the design or the owner.
