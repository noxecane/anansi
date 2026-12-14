# CI

Every pull request runs the checks a merge depends on, on GitHub Actions: the module is
tidy, the generated Templ files are committed, vet and staticcheck pass, and the tests pass
against a real Postgres and Redis. CI deploys nothing; App Platform builds `master` on push
([deploy.md](deploy.md)).

## Tools come from `go.mod`

Templ and staticcheck are declared as tools, so CI and every laptop run the same versions:

```sh
go get -tool github.com/a-h/templ/cmd/templ@$(go list -m -f '{{.Version}}' github.com/a-h/templ)
go get -tool honnef.co/go/tools/cmd/staticcheck@latest
```

Run them as `go tool templ generate` and `go tool staticcheck ./...`. The templ command must
match the templ library in `go.mod`, which is why the first line pins the version `go.mod`
already has (`go get` without a version would upgrade it): a different version generates
different `_templ.go` files, and the check below fails for the wrong reason.

## `.env.test`

Committed, and the only place test config lives. Tests read it locally and in CI alike, so a
new required variable fails in both until it's added here.

```sh
APP_ENV=test
NAME=<app>
PORT=8080

POSTGRES_HOST=localhost
POSTGRES_USER=<app>_test
POSTGRES_PASSWORD=<app>_test
POSTGRES_DATABASE=<app>_test
POSTGRES_SSL_MODE=disable

REDIS_HOST=localhost
REDIS_DB=1
```

Locally, create that role and database once; CI's service containers below are created with
the same values.

## `.github/workflows/ci.yml`

```yaml
name: CI

on:
  pull_request:

jobs:
  check:
    runs-on: ubuntu-latest

    services:
      postgres:
        image: postgres:17 # the major version production runs
        env:
          POSTGRES_USER: <app>_test
          POSTGRES_PASSWORD: <app>_test
          POSTGRES_DB: <app>_test
        ports:
          - 5432:5432
        options: >-
          --health-cmd pg_isready
          --health-interval 5s
          --health-timeout 5s
          --health-retries 10
      redis:
        image: redis:7
        ports:
          - 6379:6379
        options: >-
          --health-cmd "redis-cli ping"
          --health-interval 5s
          --health-timeout 5s
          --health-retries 10

    steps:
      - uses: actions/checkout@v4

      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod

      - name: go.mod is tidy
        run: go mod tidy -diff

      - name: Generated Templ files are committed
        run: |
          go tool templ generate
          git status --porcelain
          test -z "$(git status --porcelain)"

      - name: Vet
        run: go vet ./...

      - name: Staticcheck
        run: go tool staticcheck ./...

      - name: Test
        run: go test ./...
```

## Choices that matter

- **Pull requests only.** CI exists to stop a bad merge; `master` is built by App Platform.
- **Go's version comes from `go.mod`** (`go-version-file`), never a number in the workflow,
  so CI can't drift from the module.
- **The workflow sets no env.** Config is `.env.test`'s; the service containers repeat its
  Postgres credentials, and nothing else.
- **No secrets.** CI needs none: it talks only to its own containers.
- **`git status`, not `git diff`, checks the generated files.** A new page's `_templ.go` is
  untracked, and `git diff` doesn't see untracked files.
- **No Docker build.** The Dockerfile rarely changes; when it does, build it locally before
  merging.
