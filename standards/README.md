# Standards

How Go apps built on anansi do the routine things, so every app does them the same way and
an agent building one is reminded of the choices that matter.

anansi's packages hold what's hard to get right or must match across services (sessions,
callers, logs, tokens). A standard is different: you write the code in your app, from the
snippet here, and adapt it. Each one covers something every app needs, where more than one
way is reasonable and apps should behave the same.

## Reading them

Go modules ship this folder with anansi, so it's on disk wherever anansi is a dependency:

```sh
ls "$(go list -m -f '{{.Dir}}' github.com/noxecane/anansi)/standards"
```

Point your agent at it from the app's `CLAUDE.md`:

```md
Before writing code, read anansi's standards: `$(go list -m -f '{{.Dir}}' github.com/noxecane/anansi)/standards`.
They say how this app is built; anansi's README says what its packages do.
```

## The standards

Read them in this order when starting an app.

1. [Engineering](engineering.md): the stack, how code is laid out, tests, comments.
2. [Server](server.md): `main.go` from config to graceful shutdown.
3. [Middleware](middleware.md): what wraps every request, in what order, and why.
4. [Web pages](web.md): server-rendered pages with Templ and HTMX, error pages, static files.
5. [Database](database.md): Postgres, migrations, and tests against a real database.
6. [CI](ci.md): the checks every pull request runs, and the test config they share.

Optional, when the app runs on DigitalOcean App Platform: [Deploy](deploy.md), the Dockerfile and
the committed app spec.

When an app finds a better way, change the standard here, so the next app starts from it.
