# goserve

A modular Go (1.27) HTTP server that:

1. **Serves a single-page application** from a pluggable backend — a local directory, an **S3-compatible bucket**, a **GCS bucket**, or a reverse proxy to **another FQDN** — with client-side-routing fallback to the index document.
2. **Sends notifications through pluggable channels** — email (SMTP, [Resend](https://resend.com), or a dev logger), **Telegram** and **WhatsApp** — behind a single `notify.Sender` interface.
3. **Rate-limits and tracks notification usage per client** via a hardened identity — hashed **client IP** and/or an **HMAC-signed cookie** (strategy-configurable) — over a storage-agnostic `ratelimit.Store` (in-memory now, Redis-ready).

Everything is configured in one YAML file with **environment-variable overrides**, wired together with **dependency injection** ([`samber/do/v2`](https://do.samber.dev)) at a composition root. Docker Compose gives a full dev stack with **hot reload** ([`air`](https://github.com/air-verse/air)), Mailpit, and LocalStack. [go-task](https://taskfile.dev) automates the common flows.

## Layout

```
cmd/server            entrypoint (config → DI graph → graceful shutdown)
internal/app          composition root: samber/do/v2 providers
internal/config       viper loader: YAML + GOSERVE_* env overrides
internal/logger       slog JSON structured logger
internal/server       http.Server construction
internal/spa          SPA serving: local | s3 | gcs | proxy
internal/notify        notification channels: log | email (smtp/resend) | telegram | whatsapp
internal/api          HTTP handlers: health, notify, usage
internal/middleware   request-id, access log, recovery, client cookie, rate limit
internal/limiter      strategy-aware identity + rate-limit enforcement (IP & signed cookie)
internal/sites        per-host tenant registry (multi-site: SPA/notify/limits per hostname)
internal/token        HMAC-signed cookie tokens (client can't forge identity)
internal/ratelimit    Store interface + in-memory sliding window
deploy/               Pulumi program: build → push → Cloud Run (one config per project)
dev/sample-spa        demo SPA (also uploaded to S3 in dev)
```

## Quick start

```sh
# Local, no Docker: serves dev/sample-spa, logs notifications
task run                # or: go run ./cmd/server
# → http://localhost:8080
```

```sh
# Full dev stack: hot reload + LocalStack (S3) + Mailpit
task dev                # docker compose up --build
# → app http://localhost:8080  ·  mail UI http://localhost:8025  ·  S3 http://localhost:4566
```

`task dev` runs the app with `spa.mode=s3` against LocalStack and `notify.channel=email` (`notify.email.adapter=smtp`) against Mailpit. Open `http://localhost:8025` to see delivered emails.

Other tasks: `task test`, `task lint`, `task build`, `task dev:down`, `task list` (full list).

## Configuration

Load from `config/config.yaml` (set `GOSERVE_CONFIG` to point elsewhere) with environment overrides. Precedence: **env > file > defaults**.

Env vars use the `GOSERVE_` prefix and underscore separators: `notify.email.smtp.host` → `GOSERVE_NOTIFY_EMAIL_SMTP_HOST`.

```yaml
spa:
  mode: s3                # local | s3 | gcs | proxy
  s3:
    bucket: spa-assets
    endpoint: http://localstack:4566   # optional; enables LocalStack/MinIO
    use_path_style: true
notify:
  channel: email          # log | email | telegram | whatsapp
  email:
    adapter: smtp         # log | smtp | resend
    smtp: { host: mailpit, port: 1025 }
usage:
  strategy: ip-and-cookie  # ip | cookie | ip-and-cookie — see "Rate limiting"
  max_sends_per_window: 5
  window: 1h
  max_recipients_per_request: 50
  cookie_secret: "<generate a long random secret>"   # REQUIRED for cookie strategies
  trusted_proxies: ["10.0.0.0/8"]   # only these may set X-Forwarded-For
```

Examples:

| Goal | Setting |
| --- | --- |
| Proxy an existing app | `GOSERVE_SPA_MODE=proxy GOSERVE_SPA_PROXY_URL=https://app.example.com` |
| GCS bucket | `GOSERVE_SPA_MODE=gcs GOSERVE_SPA_GCS_BUCKET=my-app` |
| Send via Resend | `GOSERVE_NOTIFY_CHANNEL=email GOSERVE_NOTIFY_EMAIL_ADAPTER=resend GOSERVE_NOTIFY_EMAIL_RESEND_API_KEY=re_...` |
| Send via Telegram | `GOSERVE_NOTIFY_CHANNEL=telegram GOSERVE_NOTIFY_TELEGRAM_BOT_TOKEN=123:abc` |
| Raise the limit | `GOSERVE_USAGE_MAX_SENDS_PER_WINDOW=50` |
| Cap recipients per request | `GOSERVE_USAGE_MAX_RECIPIENTS_PER_REQUEST=10` |
| IP-only limiting (no cookies/secret) | `GOSERVE_USAGE_STRATEGY=ip` |
| Plain-HTTP dev | `GOSERVE_USAGE_COOKIE_SECURE=false` |

## API

| Route | Description |
| --- | --- |
| `GET /healthz` | Liveness probe |
| `POST /api/v1/notify` | Send a notification through the site's channel. Body: `{"to":["..."],"subject":"...","text":"..."}` (or `html`). `to` is channel-specific (email / chat id / phone number). Responses `202` / `400` / `429` / `502` |
| `GET /api/v1/usage` | Current usage for the identified client: `{"client_id":...,"usage":{"used":2,"limit":5,"remaining":3,"window":"1h0m0s"}}` |
| `GET /` | The SPA (index-document fallback for client-side routes) |

Rate limiting: clients are identified by their **real IP address** (hashed) and/or an **HMAC-signed `gs_id` cookie** (issued on first request, HTTP-only). The strategy decides which identity is enforced:

- `ip` — one budget per IP. Cookies can't help; rotating or dropping them changes nothing.
- `cookie` — one budget per signed cookie. Tokens are signed with `usage.cookie_secret`, so clients cannot forge identity — but they can still rotate cookies, which is why `ip-and-cookie` is the default.
- `ip-and-cookie` — **both** budgets are enforced and the stricter one governs. A caller who rotates cookies still exhausts the shared per-IP budget, and a shared-NAT house is additionally capped per browser.

When the budget is exhausted, `POST /api/v1/notify` returns `429` with `Retry-After` and `X-RateLimit-*` headers. `usage.max_recipients_per_request` caps how many recipients a single call may carry, and `usage.trusted_proxies` controls which proxies may supply `X-Forwarded-For` (empty list = the header is never trusted).

> **Production:** set `GOSERVE_USAGE_COOKIE_SECRET` to a long random value. The server fails fast at startup if the strategy uses cookies and no secret is configured.

Behind Cloud Run, set `GOSERVE_USAGE_CLIENT_IP_SOURCE=x_forwarded_for` so rate limiting keys on the real caller IP (Cloud Run appends it last to `X-Forwarded-For`).

## Multi-site (one service, many hostnames)

`goserve` can act as a **multi-tenant origin** for similar frontend projects:
the `Host` header selects the site configuration, and each site gets its own
SPA backend, notification channel and rate-limit budget. Unknown hosts get `404`.

```yaml
sites:
  - host: dge.ferroeacciaio.it
    spa:
      mode: gcs
      gcs:
        bucket: cdn-webapps-rto103ls-data
        prefix: dge-ferro-e-acciaio/latest/   # versioned SPA path in the bucket
    notify:
      channel: email                          # log | email | telegram | whatsapp
      email:
        adapter: resend
        from: "dge <no-reply@dge.ferroeacciaio.it>"
    usage:
      max_sends_per_window: 50
      max_recipients_per_request: 10
      window: 1h
```

- Routing: middleware resolves `r.Host` (lowercase, port stripped) → site; SPA
  handler, `POST /api/v1/notify` and `GET /api/v1/usage` use that site's sender,
  fetcher and budget.
- Rate limits are **per site** (independent budgets); identity/cookie settings
  stay global.
- When `sites` is empty the top-level `spa`/`notify`/`usage` keys serve as a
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

## Modularity

- **SPA backend** — implement `spa.Fetcher` or switch `spa.mode`; no handler changes.
- **Notification channel** — implement `notify.Sender` and register it in `notify.New`.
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
docker run --rm -p 8080:8080 -e GOSERVE_SPA_MODE=s3 -e GOSERVE_SPA_S3_BUCKET=my-app goserve:latest
```