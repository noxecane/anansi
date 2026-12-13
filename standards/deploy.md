# Deploy

Optional: for apps that run on [DigitalOcean App Platform](https://docs.digitalocean.com/products/app-platform/).
App Platform builds the app from its Dockerfile on every push to `master`. `.do/app.yaml`,
committed in the repo, records how it runs.

## Dockerfile

```dockerfile
# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download && go mod verify

COPY . .

ARG TARGETOS
ARG TARGETARCH
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-w -s" -o /app/server ./cmd/server

# distroless ships a current CA bundle, so TLS to Postgres and Loki works as is
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

COPY --from=builder --chown=nonroot:nonroot /app/server .
COPY --from=builder --chown=nonroot:nonroot /app/public ./public
COPY --from=builder --chown=nonroot:nonroot /app/sql ./sql

# the source tree isn't in the image (and -trimpath drops its path), so point at sql/
ENV MIGRATIONS_DIR=/app/sql

USER nonroot:nonroot

ENTRYPOINT ["/app/server"]
```

- **A static binary on distroless, as `nonroot`.** No shell or package manager in the image,
  and nothing runs as root.
- **`public/` and `sql/` are copied next to the binary.** The server serves `public/` from
  its working directory ([web.md](web.md)) and migrates from `MIGRATIONS_DIR` at boot
  ([database.md](database.md)).

## `.do/app.yaml`

```yaml
# <app>'s App Platform spec: the record of how production runs.
#
# App Platform doesn't read this file on push. Every change is: edit this file, then
#   doctl apps update <app-id> --spec .do/app.yaml
# never the dashboard, so the file and the app can't drift.
#
# The update REPLACES the whole spec: anything missing here (envs, domains,
# alerts, vpc, ingress) is removed. Always start from this committed file.
#
# Secrets are committed as the EV[1:...] values App Platform returns; only it
# can decrypt them. Never commit the plaintext.
name: <app>
region: lon
alerts:
- rule: DEPLOYMENT_FAILED
- rule: DOMAIN_FAILED
domains:
- domain: <app>.example
  type: PRIMARY
ingress:
  rules:
  - component:
      name: <app>
    match:
      path:
        prefix: /
services:
- name: <app>
  dockerfile_path: /Dockerfile
  source_dir: /
  github:
    repo: <owner>/<repo>
    branch: master
    deploy_on_push: true
  http_port: 8080
  instance_count: 1
  instance_size_slug: apps-s-1vcpu-1gb
  health_check:
    http_path: /health
    initial_delay_seconds: 10
    period_seconds: 10
    timeout_seconds: 2
    success_threshold: 1
    failure_threshold: 3
  envs:
  - key: APP_ENV
    scope: RUN_TIME
    value: production
  - key: NAME
    scope: RUN_TIME
    value: <app>
  - key: PORT
    scope: RUN_TIME
    value: "8080"
  - key: POSTGRES_HOST
    scope: RUN_TIME
    value: <private host>
  - key: POSTGRES_PORT
    scope: RUN_TIME
    value: "25060"
  - key: POSTGRES_USER
    scope: RUN_TIME
    value: <app>
  - key: POSTGRES_PASSWORD
    scope: RUN_TIME
    type: SECRET
    value: EV[1:...]
  - key: POSTGRES_DATABASE
    scope: RUN_TIME
    value: <app>
  - key: REDIS_HOST
    scope: RUN_TIME
    value: <private host>
  - key: REDIS_PASSWORD
    scope: RUN_TIME
    type: SECRET
    value: EV[1:...]
  - key: LOKI_URL
    scope: RUN_TIME
    type: SECRET
    value: EV[1:...]
vpc:
  id: <vpc-id>
```

The envs are the fields of the `Env` struct ([server.md](server.md)); add the app's own the
same way. `PORT` must match `http_port`.

## Changing the app

1. Edit `.do/app.yaml`.
2. Apply it: `doctl apps update <app-id> --spec .do/app.yaml`. It redeploys.
3. Commit the file.

To add or change a secret, put its plaintext in the file locally with `type: SECRET`, apply,
then run `doctl apps spec get <app-id>` and copy the `EV[1:...]` value it returns over the
plaintext before committing. Applying an `EV[...]` value keeps that secret as it is.

## Choices that matter

- **The file is the only way in.** A change made in the dashboard is lost at the next
  `doctl apps update`, because the update replaces the whole spec with the file.
- **A readiness check only.** `health_check` takes an instance out of traffic while
  `/health` fails, and a deploy goes live once its new instance passes. Don't add a
  `liveness_health_check` pointed at `/health`: a failing liveness check restarts the app,
  so it would restart whenever Postgres or Redis is down, which a restart can't fix. A Go
  app that crashes exits and App Platform restarts it anyway; if an app ever needs a
  liveness check, give it an endpoint that checks nothing but the process.
- **Health check timing** is a starting point; adjust it from what production shows.
  - `timeout_seconds: 2`: pings over the VPC take milliseconds; 2s leaves room for a first
    connection's TLS handshake and still fails a database that's slow. It is also the
    deadline `/health`'s checks run under ([server.md](server.md)).
  - `period_seconds: 10`, `failure_threshold: 3`: an instance leaves traffic after about 30s
    of failures, not after one slow ping.
  - `initial_delay_seconds: 10`: the app migrates before it listens.
- **Postgres and Redis on private hosts, in the app's VPC.** Use their private hostnames and
  the VPC they're in; the VPC must be in the datacenter of the app's `region`. Postgres
  connects over TLS (`POSTGRES_SSL_MODE` defaults to `require`). If a database has trusted
  sources turned on, add the app's VPC egress IP to them.
- **Every env is `RUN_TIME`, secrets above all.** The Go build reads no env, and a secret
  available at build time can end up in build logs or image layers. Never give a secret
  `RUN_AND_BUILD_TIME`.
- **`LOKI_URL` is a secret.** It carries Loki's credentials.
- **The client's IP is in `do-connecting-ip`**, not `X-Forwarded-For` or `r.RemoteAddr`
  ([middleware.md](middleware.md)).
