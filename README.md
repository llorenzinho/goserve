# goserve

A modular Go (1.27) **API gateway** built on [Gin](https://gin-gonic.com) that:

1. **Forwards API calls to internal services** — each route maps a path prefix to an upstream URL, with an allow-list of HTTP methods, an optional prefix strip, a per-route timeout and body limit. A route is **public** or **requires a bearer token** (presence only); either way the client's `Authorization` header is passed through unchanged and the internal service validates it — the gateway never holds or substitutes credentials.
2. **Applies the security policies at the edge** — CORS ([`gin-contrib/cors`](https://github.com/gin-contrib/cors)), security headers ([`gin-contrib/secure`](https://github.com/gin-contrib/secure) + Permissions-Policy/COOP), request IDs ([`gin-contrib/requestid`](https://github.com/gin-contrib/requestid)), path-traversal guard, anti-spoofing of forwarding headers, upstream fingerprint stripping and **per-client rate limiting** (hashed client IP and/or HMAC-signed cookie) over a storage-agnostic `ratelimit.Store`.
3. **Serves a single-page application** for every other path, from a pluggable backend — a local directory, an **S3-compatible bucket**, a **GCS bucket**, or a reverse proxy to **another FQDN** — with client-side-routing fallback to the index document.

Email/notification sending moved to a dedicated service; this repo no longer sends messages.

Everything is configured in one YAML file with **environment-variable overrides**, wired together with **dependency injection** ([`samber/do/v2`](https://do.samber.dev)) at a composition root. Docker Compose gives a full dev stack with **hot reload** ([`air`](https://github.com/air-verse/air)), LocalStack and an example internal API. [go-task](https://taskfile.dev) automates the common flows.

## Layout

```
cmd/server            entrypoint (config → DI graph → graceful shutdown)
cmd/example-api       tiny internal service used in dev and integration tests
internal/app          composition root: samber/do/v2 providers, root gin engine
internal/config       viper loader: YAML + GOSERVE_* env overrides, validation
internal/gateway      gateway routes: reverse proxy, credential policy, per-route chain
internal/middleware   gin middleware: request-id, access log, recovery, security headers,
                      CORS, path guard, body limit, bearer check, client cookie, rate limit
internal/sites        per-host tenant registry (gateway routes + SPA per hostname)
internal/spa          SPA serving: local | s3 | gcs | proxy
internal/api          handlers answered by the gateway itself (health)
internal/limiter      strategy-aware identity + rate-limit enforcement (IP & signed cookie)
internal/token        HMAC-signed cookie tokens (client can't forge identity)
internal/ratelimit    Store interface + in-memory sliding window
internal/exampleapi   handlers of cmd/example-api
test/integration      end-to-end tests (build tag `integration`)
test/skill            goserve-spa skill templates validated against the gateway (build tag `skill`)
plugins/goserve       Claude Code / opencode plugin: the goserve-spa skill (linked from skills/, .opencode/skills/)
deploy/               Pulumi program: build → push → Cloud Run (one config per project)
dev/sample-spa        demo SPA (also uploaded to S3 in dev)
```

## Quick start

```sh
# Local, no Docker: serves dev/sample-spa, no gateway routes
task run                # or: go run ./cmd/server
# → http://localhost:8080
```

```sh
# Full dev stack: hot reload + LocalStack (S3) + example-api behind the gateway
task dev                # docker compose up --build
# → app http://localhost:8080  ·  S3 http://localhost:4566
curl localhost:8080/api/public/ping
curl -X POST -H 'Authorization: Bearer any' localhost:8080/api/orders -d '{"item":"rebar","quantity":3}'
```

`task dev` loads [`config/dev.yaml`](config/dev.yaml): the SPA comes from LocalStack and `/api/*` is forwarded to the `example-api` container (not published on the host — reachable only through the gateway).

Other tasks: `task test`, `task test:integration`, `task lint`, `task build`, `task run:example-api`, `task dev:down`, `task list` (full list).

## Configuration

Load from `config/config.yaml` (set `GOSERVE_CONFIG` to point elsewhere) with environment overrides. Precedence: **env > file > defaults**.

Env vars use the `GOSERVE_` prefix and underscore separators: `spa.s3.bucket` → `GOSERVE_SPA_S3_BUCKET`. Lists of objects (`gateway.routes`, `sites`) can only be set in the file.

### Gateway routes

```yaml
gateway:
  cors:
    allow_origins: ["https://app.example.com"]   # empty = CORS disabled; "*" not allowed with credentials
    allow_headers: [Authorization, Content-Type, X-Request-ID]
    expose_headers: [X-Request-ID, X-RateLimit-Limit, X-RateLimit-Remaining, Retry-After]
    allow_credentials: false
    max_age: 12h
  routes:
    - prefix: /api/orders              # matches /api/orders and /api/orders/*
      upstream: https://orders.internal.example.com/v1
      strip_prefix: true               # /api/orders/42 → /v1/42
      methods: [GET, POST]             # anything else → 405
      timeout: 10s                     # upstream response headers (default 30s) → 504
      stream_write_timeout: 10m        # SSE / long streams: replaces server.write_timeout for this route (default: 0 = keep it)
      max_body_bytes: 1048576          # default 1 MiB → 413
      forward_cookies: false           # default: Cookie never forwarded
      cors:
        mode: site                     # site (default) | passthrough: the upstream owns CORS for this route
      auth:
        required: true                 # 401 without "Authorization: Bearer <token>"; false = public route
      rate_limit:
        enabled: true                  # dedicated budget for this route, per client
        max_requests_per_window: 60    # default usage.max_requests_per_window
        window: 1m                     # default usage.window
```

The client's `Authorization` header always reaches the upstream unchanged, on public and protected routes alike. The gateway **never verifies tokens** and never adds credentials of its own: `auth.required` only keeps anonymous traffic off a route, so **every upstream must validate the token itself** (signature, issuer, audience, expiry). A forged token passes the gateway and is rejected by the service.

Rules (checked at startup, with the offending `gateway.routes[i]` in the error):

- prefixes start with `/`, have no trailing slash, contain only unreserved URL characters, are unique and **never nested** (`/api` and `/api/orders` cannot coexist) and cannot shadow `/healthz`;
- `upstream` is an absolute `http(s)` URL.

### Streaming responses (`stream_write_timeout`)

`server.write_timeout` (default 60s) bounds the whole response, so it cuts SSE and other long streams. A route with `stream_write_timeout` moves the write deadline of its responses to `now + stream_write_timeout` (via `http.ResponseController`); other routes keep `server.write_timeout`. The value is an absolute cap on the response, not an idle timeout. Flushing is immediate (`httputil.ReverseProxy` flushes `text/event-stream`).

`server.read_timeout` (default 15s) is not changed by it: it bounds reading the request, so a long upload (a big POST body) must fit in it. It does not cut a response already streaming. `timeout` is separate and bounds only the wait for upstream response headers.

### CORS passthrough (`cors.mode`)

By default the site's `gateway.cors` policy answers every route. A route with `cors: {mode: passthrough}` leaves CORS to its upstream (e.g. a service that already implements it):

- the site CORS middleware is skipped, so a foreign origin is not rejected with `403` by the gateway;
- `OPTIONS` (preflight) is forwarded to the upstream and its answer is returned as is. The bearer check is skipped for the preflight (browsers send none); body limit and rate limit still apply;
- upstream `Access-Control-*` response headers are kept (other fingerprint headers are still stripped).

Other routes of the site are unchanged. **Security:** the site policy also rejects foreign origins (`403`), which is a CSRF barrier; passthrough removes it. The upstream alone owns origin enforcement and must implement its own policy. Passthrough routes must authenticate with non-ambient credentials, i.e. the `Authorization: Bearer` header, which a cross-site page cannot attach. For this reason `cors.mode: passthrough` combined with `forward_cookies: true` is rejected at startup.

### Calling Cloud Run services (`upstream_auth`)

Internal services on Cloud Run usually admit only listed invokers (`roles/run.invoker`). A route authenticates **the gateway itself** to such a service with:

```yaml
    - prefix: /api/guser
      upstream: https://guser-xyz-ew.a.run.app/guser/v1
      strip_prefix: true
      methods: [GET, POST, PATCH, DELETE]
      auth: { required: true }
      upstream_auth:
        mode: google_id_token          # none (default) | google_id_token
        # audience: https://guser-xyz-ew.a.run.app   # default: scheme+host of upstream
```

The gateway obtains a Google-signed ID token (Application Default Credentials: the metadata server on Cloud Run) and sends it in `X-Serverless-Authorization`; Cloud Run verifies and strips it. The client's `Authorization` header is still forwarded unchanged, so the service keeps verifying the end user. An `X-Serverless-Authorization` sent by a client is always dropped. The server fails at startup when no ID token source is available, and answers a generic `502` if a token cannot be refreshed.

Grant access by adding the gateway's service account (`pulumi stack output service_account`) to the service's `access.callers`. In local development leave `upstream_auth` out: the compose services have no IAM.

### Security

Applied to every response, gateway and SPA alike:

- `security.*` headers: HSTS, `X-Frame-Options`, `X-Content-Type-Options: nosniff`, `Referrer-Policy`, optional CSP, `Permissions-Policy`, `Cross-Origin-Opener-Policy`.
- Request paths with dot-segments, encoded slashes/backslashes or control characters are rejected (`400`) before routing.
- `X-Request-ID` is accepted only when well-formed, otherwise regenerated; it is propagated upstream.
- Inbound `Forwarded`/`X-Forwarded-*`/`X-Real-IP` are discarded; the gateway sets `X-Forwarded-For` to the client IP it resolved (`usage.client_ip_source` / `usage.trusted_proxies`) and `X-Forwarded-Host`.
- Upstream `Server`/`X-Powered-By` and `Access-Control-*` headers are stripped (the gateway owns CORS, except on `cors.mode: passthrough` routes, which keep `Access-Control-*`); upstream errors return a generic JSON `502`/`504` without internal addresses.
- `OPTIONS` is answered by the gateway and not forwarded (except on `cors.mode: passthrough` routes); `server.max_header_bytes` and the HTTP server timeouts bound slow or oversized requests.

### Per-site and per-path security headers

A site can override the global `security.*` headers, site-wide and per path, under `sites[].security`. The override runs after the global headers, on every response of the site (SPA, SPA fallback and proxied gateway routes). Without the key nothing changes.

```yaml
sites:
  - host: cdn.example.com            # widget CDN: only /preview.html may be framed, by the dashboard
    spa: { mode: gcs, gcs: { bucket: assist-widget } }
    security:
      paths:
        - path: /preview.html
          set: { Content-Security-Policy: "frame-ancestors https://app.example.com" }
          remove: [X-Frame-Options]   # every other path keeps the global X-Frame-Options: DENY
  - host: app.example.com            # dashboard: may embed the CDN preview
    spa: { mode: gcs, gcs: { bucket: assist-dashboard } }
    security:
      headers:
        Content-Security-Policy: "default-src 'self'; frame-src https://cdn.example.com"
  - host: www.example.com            # landing
    spa: { mode: gcs, gcs: { bucket: assist-landing } }
    security:
      headers:
        Content-Security-Policy: "default-src 'self'; img-src 'self' data:"
```

- `headers`: set on every response of the site, replacing the global value. Values must be non-empty, so a header cannot be dropped site-wide by accident (use the global `security.*` keys for that).
- `paths[]`: exactly one of `path` (exact match) or `prefix` (request path starts with it; must begin and end with `/`, so it matches whole path segments only, no wildcards; a prefix rule also covers SPA fallback responses under it), plus `set` and/or `remove`. Only the most specific matching rule applies: an exact `path` beats any `prefix`, a longer `prefix` beats a shorter one; its `set`/`remove` layer over `headers`. `set` wins over `remove` for the same header.
- Allowed header names (case-insensitive): `Content-Security-Policy`, `Content-Security-Policy-Report-Only`, `X-Frame-Options`, `Referrer-Policy`, `Permissions-Policy`, `Cross-Origin-Opener-Policy`, `Cross-Origin-Embedder-Policy`, `Cross-Origin-Resource-Policy`, `Strict-Transport-Security`, `X-Content-Type-Options`. The last two can be set but never removed. Unknown names, duplicate rules, empty rules and invalid paths fail at startup.
- When framing is allowed by CSP `frame-ancestors`, remove `X-Frame-Options` on that path: browsers combine both, and `DENY` would still block the frame.

### Rate limiting

Routes with `rate_limit.enabled` get their own budget. Clients are identified by their **real IP address** (hashed) and/or an **HMAC-signed `gs_id` cookie**, depending on `usage.strategy`:

- `ip` (default) — one budget per IP.
- `cookie` — one budget per signed cookie (requires `usage.cookie_secret`).
- `ip-and-cookie` — **both** budgets enforced; the stricter one governs (requires `usage.cookie_secret`).

When a budget is exhausted the gateway returns `429` with `Retry-After` and `X-RateLimit-*` headers. Behind Cloud Run, set `GOSERVE_USAGE_CLIENT_IP_SOURCE=x_forwarded_for` so limits key on the real caller IP.

## API

| Route | Description |
| --- | --- |
| `GET /healthz` | Liveness probe (answered by the gateway) |
| `<route prefix>/*` | Forwarded to the route's upstream |
| `GET /*` | The SPA (index-document fallback for client-side routes) |

## Example internal API

[`cmd/example-api`](cmd/example-api) is a tiny service used by `task dev` and the integration tests: `GET /v1/public/ping`, `GET|POST /v1/orders`, `GET /v1/orders/{id}` and `GET /v1/me` (validate the bearer token: it must equal `EXAMPLE_API_TOKEN` when set, otherwise any non-empty token is accepted) and `/v1/echo/*` (reports what it received — handy to inspect forwarding).

```sh
EXAMPLE_API_TOKEN=secret task run:example-api   # :9000
```

## Tests

- `task test` — unit tests (`go test -race -cover ./...`).
- `task test:integration` — [`test/integration`](test/integration) loads a real YAML config through `config.Load`, builds the full DI graph and drives a real gateway server in front of a real example-api over TCP: public/protected routes, token passthrough and upstream-side validation, header hygiene, CORS, 405/413/429/502, path traversal and SPA fallback.

## Multi-site (one service, many hostnames)

`goserve` can act as a **multi-tenant origin** for similar frontend projects:
the `Host` header selects the site configuration, and each site gets its own
SPA backend, gateway routes (with CORS policy) and rate-limit budget. Unknown hosts get `404`.

```yaml
sites:
  - host: dge.ferroeacciaio.it
    spa:
      mode: gcs
      gcs:
        bucket: cdn-webapps-rto103ls-data
        prefix: dge-ferro-e-acciaio/latest/   # versioned SPA path in the bucket
    gateway:
      cors:
        allow_origins: ["https://dge.ferroeacciaio.it"]
      routes:
        - prefix: /api/orders
          upstream: https://orders-xyz.a.run.app
          strip_prefix: true
          methods: [GET, POST]
          auth: { required: true }
    usage:
      max_requests_per_window: 50
      window: 1m
```

- Routing: the root gin engine resolves `r.Host` (lowercase, port stripped) →
  site, and hands the request to the site's own gin engine: gateway routes
  first, the SPA for every other path.
- Rate limits are **per site and per route** (independent budgets);
  identity/cookie settings stay global.
- When `sites` is empty the top-level `spa`/`gateway`/`usage` keys serve as a
  single site matching any host (legacy behavior).
- On Cloud Run, Pulumi renders the `sites` block into the app config, stores it
  in Secret Manager and mounts it at `/app/config/config.yaml`.
- DNS is managed outside this repo; the hostname must reach the container with
  its `Host` header intact (direct DNS, Cloudflare, or a Cloud Run domain
  mapping).

## Deploy to Cloud Run (Pulumi + GitHub Actions)

[`deploy/`](deploy/) contains a Pulumi program and a **GitHub Actions tag
pipeline** that builds the container image and pushes it to Artifact Registry.
**Deployment is manual**: you run `pulumi up` locally referencing the pushed
image **by digest** (the workflow prints the exact reference). Pulumi never
builds images. The program is reused for any number of projects — each
deployment is one config file under [`deploy/configs/`](deploy/configs/).

```sh
git tag v1.2.3 && git push origin v1.2.3   # CI: test + build + push (no deploy)
```

The full, copy-pasteable setup (init git → GCP APIs → Workload Identity
Federation → deployer service account → state bucket → GitHub variables/secrets
→ build image → manual `pulumi up`) is documented step by step in
[`deploy/README.md`](deploy/README.md).

Key points:

- **Credentials** — GitHub authenticates to GCP keylessly via Workload Identity
  Federation; Pulumi state lives in a GCS bucket (`pulumi login gs://…`).
- **Configuration** — one viper-managed, go-playground/validator-checked YAML
  per deployment under `deploy/configs/`; secrets come from
  `GOSERVE_DEPLOY_*` env vars and go into Secret Manager.
- **Costs** — Cloud Run runs with `min_instances: 0` so it scales to zero (no
  idle instances); the rest falls mostly inside GCP free tiers.
- **Taskfile** — `task deploy:preview` / `deploy:up` / `deploy:down`
  (`STACK=<name>`) wrap the Pulumi commands for manual deploys.

## Claude Code / opencode plugin

The `goserve-spa` skill helps build React SPAs served by this gateway in a
frontend repository: it defines the routes the site exposes (dev and
production), scaffolds the SPA (Vite, React, TanStack Query, OIDC + PKCE) with a
docker-compose stack where goserve serves the live build in front of GUser (and
optionally the app's Go backend, Blobster, Gotifier), and the release to GCS +
the goserve site entry. It works with the `guser`, `goken`,
`go-cloud-run-scaffold`, `gotifier-client` and `blobster-client` skills.

```
/plugin marketplace add llorenzinho/goserve      # Claude Code
/plugin install goserve@goserve
task skill:install                               # opencode / local checkout (symlinks)
```

`task skill:smoke` validates the templates (rendering, gateway config load,
`docker compose config`, SPA typecheck and build). See
[`plugins/goserve`](plugins/goserve).

## Modularity

- **SPA backend** — implement `spa.Fetcher` or switch `spa.mode`; no handler changes.
- **Gateway route** — pure configuration (`gateway.routes`); per-route middleware lives in `gateway.(*Gateway).chain`.
- **Rate-limit storage** — implement `ratelimit.Store` (3 methods) and swap the `MemoryStore` provider in `internal/app`; the limiter, middleware and API are untouched.
- **DI graph** — every implementation is chosen by config or by one provider line in `internal/app/app.go`; tests inject fakes directly.

## Development tooling

- **Taskfile** — `sh -c "$(curl --location https://taskfile.dev/install.sh)" -- -d`, then `task setup`.
- **hot reload** — `air` (used automatically in `task dev`; standalone with `task air`).
- **lint** — `golangci-lint` with `.golangci.yml`; run `task lint`.
- **tests** — `task test` runs `go test -race -cover ./...`.

## Production image

```sh
task docker:build
docker run --rm -p 8080:8080 -v $PWD/config:/config -e GOSERVE_CONFIG=/config/config.yaml \
  -e GOSERVE_SPA_MODE=s3 -e GOSERVE_SPA_S3_BUCKET=my-app goserve:latest
```