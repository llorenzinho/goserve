# __APP_NAME__

React SPA served by [goserve](https://github.com/llorenzinho/goserve), the
gateway that also exposes the APIs it uses. Same shape in development and
production:

| Path | Served by | Dev upstream | Prod upstream |
| --- | --- | --- | --- |
| `/` and client routes | goserve (SPA) | `./dist` (live build) | `gs://__GCS_BUCKET__/__GCS_PREFIX__/latest/` |
| `/api/guser/*` | GUser (`/guser/v1`) | compose `guser` | `__GUSER_URL__` |
<!-- @backend:begin -->
| `/api/__BACKEND_SLUG__/*` | app API (`/__BACKEND_SLUG__/v1`) | compose `backend` | `__BACKEND_URL__` |
<!-- @backend:end -->

The browser only talks to the gateway (same origin, no CORS). The access token
of the signed-in user is sent to `/api/*`; the gateway requires it on protected
routes and forwards it unchanged; each service verifies it.

## Develop

Requirements: Docker, [go-task](https://taskfile.dev), Node 24 with corepack
(only for editor tooling), `gcloud auth configure-docker europe-west1-docker.pkg.dev`
once (stack images come from Artifact Registry).

```sh
task dev          # http://localhost:8080 — login on the mock IdP with any username
task dev:full     # + Blobster, Gotifier, Pub/Sub, GCS emulator, Mailpit (http://localhost:8025)
<!-- @backend:begin -->
task dev:backend  # + the Go API from ../__BACKEND_DIR__ (hot reload with air)
<!-- @backend:end -->
task dev:down
```

Hot reload: the `web` container runs `vite build --watch`; every change rebuilds
`dist/`, which the gateway container serves immediately (`gateway/dev.yaml`,
`spa.mode: local`, no cache) — the same code path as the production bucket.
Reload the page to see the change.

Configuration: `.env.development` (dev build) and `.env.production` (release
build) hold the public OIDC settings; `gateway/dev.yaml` the dev gateway;
`dev/idp/config.json` the audiences of the dev access tokens.

## Release

Tag `vX.Y.Z` → `.github/workflows/release.yml` builds, uploads to
`gs://__GCS_BUCKET__/__GCS_PREFIX__/vX.Y.Z/` and promotes it to `latest/`,
which goserve serves. Rollback: `task release:rollback VERSION=vX.Y.Z`.

First release: add `gateway/site.prod.yaml` under `sites:` of the goserve
deployment config and `pulumi up` there; add the gateway service account
(`pulumi stack output service_account`) to `access.callers` of GUser and of the
app API.
