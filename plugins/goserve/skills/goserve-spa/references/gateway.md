# Gateway routes (goserve)

Two files describe the same site; keep them in sync:

| File | Used by | SPA from | Upstreams | `upstream_auth` |
| --- | --- | --- | --- | --- |
| `gateway/dev.yaml` | compose service `gateway` (whole goserve config) | `./dist` mounted at `/spa`, `cache_ttl: 0s` | compose services | none |
| `gateway/site.prod.yaml` | one entry of `sites:` in goserve `deploy/configs/<stack>.yaml` | `gs://<bucket>/<prefix>/latest/` | Cloud Run URLs | `google_id_token` |

## Route options

```yaml
- prefix: /api/orders            # matches /api/orders and /api/orders/*; not /api/ordersx
  upstream: https://orders-xyz.a.run.app/orders/v1   # absolute http(s); its path is prepended
  strip_prefix: true             # /api/orders/42 -> /orders/v1/42 ; /api/orders -> /orders/v1
  methods: [GET, POST, PUT, PATCH, DELETE]   # others -> 405; OPTIONS answered by the gateway
  timeout: 30s                   # wait for upstream headers (default 30s) -> 504
  max_body_bytes: 1048576        # default 1 MiB -> 413
  forward_cookies: false         # default: the Cookie header is not forwarded
  auth:
    required: true               # 401 without "Authorization: Bearer <token>" (presence only)
  upstream_auth:
    mode: google_id_token        # none (default) | google_id_token
    # audience: https://orders-xyz.a.run.app   # default: scheme+host of upstream
  rate_limit:
    enabled: true                # per-client budget of this route
    max_requests_per_window: 60  # default: site/global usage
    window: 1m
```

Validated at gateway startup (error names `sites[i].gateway.routes[j]`):
prefixes start with `/`, no trailing slash, only `[A-Za-z0-9._~-]` segments,
unique, **not nested**, not `/healthz`; methods uppercase.

## Credentials

- The client's `Authorization` header always reaches the upstream unchanged.
  `auth.required` only rejects anonymous calls: **the service verifies the
  token** (goken). A forged token passes the gateway and gets 401 from the service.
- `upstream_auth: google_id_token` adds the **gateway's** identity for Cloud Run
  IAM in `X-Serverless-Authorization` (Cloud Run verifies and strips it). It
  never replaces the user's token. A client-sent `X-Serverless-Authorization`
  is always dropped. Grant: gateway service account (`pulumi stack output
  service_account` in goserve/deploy) in the service's `access.callers`.
- The gateway holds no API keys and never substitutes credentials.

## What the gateway adds or removes

- Adds `X-Forwarded-For` (client IP it resolved), `X-Forwarded-Host`,
  `X-Forwarded-Proto`, `X-Request-ID` (propagated, echoed in the response).
- Drops client `Forwarded`/`X-Forwarded-*`/`X-Real-IP`, the `Cookie` header
  (unless `forward_cookies`), upstream `Server`/`X-Powered-By` and upstream
  `Access-Control-*` headers.
- Security headers on every response (HSTS, nosniff, frame options, referrer,
  permissions policy, COOP; CSP when configured in goserve `security`).

## Errors the SPA sees

| Status | From | Meaning |
| --- | --- | --- |
| 400 `invalid request path` | gateway | dot-segments, encoded slashes, control chars |
| 401 `missing bearer token` | gateway | protected route without a token (log in) |
| 401 `unauthenticated` | service | token invalid/expired/wrong audience |
| 403 | service | not allowed (GUser: `not_registered` → `POST /me`) |
| 404 `route not found` (JSON with `request_id`) | service | path unknown to the service (check `strip_prefix`/upstream base path, service version) |
| 405 | gateway | method not in `methods` |
| 413 | gateway | body over `max_body_bytes` |
| 429 + `Retry-After` | gateway | route rate limit |
| 502 `upstream unavailable` | gateway | service down / unreachable / gateway credential unavailable |
| 504 `upstream timeout` | gateway | no response headers within `timeout` |

## CORS

Not needed: SPA and APIs share the origin. Keep `cors.allow_origins: []`.
Only add origins for *other* sites calling these APIs from a browser.

## Rate limiting

Opt-in per route; identity is the client IP (default `usage.strategy: ip`),
budget per route and per site, in memory per gateway instance (with N Cloud Run
instances a client can get up to N× the budget).
