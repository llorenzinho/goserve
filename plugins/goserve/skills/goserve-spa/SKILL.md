---
name: goserve-spa
description: Use when building or changing a React SPA (frontend repository) that is served by the goserve gateway and calls the stack's APIs through it — GUser, the app's own Go backend (go-cloud-run-template), anything reached under /api. Defines what the gateway exposes (SPA + API routes, dev and production), scaffolds the SPA (Vite, React, TanStack Query, OIDC login with PKCE) with a docker-compose dev stack where the gateway serves the live build (hot reload) in front of real services, and the release to GCS + goserve site config. Also use for questions about gateway routes, upstream_auth, the dev IdP, or why an /api call returns 401/403/404/429/502.
---

# React SPA on goserve

goserve is both the **web server of the SPA** and the **API gateway** of the
app: `/` serves the build, `/api/<service>/*` forwards to internal services.
The browser only ever talks to the gateway (same origin: no CORS, no absolute
API URLs). Development reproduces production: the gateway container serves the
live build and forwards to real services.

```
browser ─▶ goserve ─▶ /                 SPA (dev: ./dist  |  prod: gs://<bucket>/<app>/latest/)
                  ├─▶ /api/guser/*      GUser /guser/v1/*
                  └─▶ /api/<backend>/*  app API /<backend>/v1/*  (optional, go-cloud-run-template)
```

Other skills of the stack, load them when the task touches their area:

| Skill | When |
| --- | --- |
| `guser` | users, `/me` registration, organizations, memberships; the TS SDK (`baseUrl: "/api/guser"`) |
| `goken` | backend token verification (Gin middleware), ZITADEL projects/roles, SPA client setup |
| `go-cloud-run-scaffold` | creating the app's Go backend |
| `gotifier-client`, `blobster-client` | notifications / files — **backend only, never from the browser** |

## 1. Collect the answers

Ask only for what is missing; defaults in brackets. Values marked CHANGE-ME
can be filled later, before the first release.

| Answer | Flag of `scripts/scaffold.sh` |
| --- | --- |
| App name; slug [name lower-kebab] | `--name`, `--slug` |
| Target directory [`./<slug>`, or the current repo with `--force`] | `--dir` |
| Production hostname [`<slug>.example.com`] | `--site-host` |
| GCS bucket [`cdn-webapps-rto103ls-data`] and prefix [`<slug>`] | `--bucket`, `--prefix` |
| ZITADEL issuer, SPA client id, scopes (one `urn:zitadel:iam:org:project:id:<id>:aud` per API) | `--oidc-issuer`, `--oidc-client-id`, `--oidc-scope` |
| GUser Cloud Run URL | `--guser-url` |
| App backend? slug (= its `base_path`), Cloud Run URL, checkout dir [`../<slug>`] | `--backend`, `--backend-url`, `--backend-dir` |

## 2. Define what is exposed

Write the route table with the user before generating anything; it becomes
`gateway/dev.yaml` and `gateway/site.prod.yaml` (keep them in sync). Rules:

- One prefix per service under `/api`, **never nested** (`/api/guser` and
  `/api/guser/x` cannot coexist), never `/healthz`, never a client-side route.
- `strip_prefix: true` + upstream including the service base path
  (`http://guser:8080/guser/v1`): `/api/guser/me` → `/guser/v1/me`.
- `auth.required: true` on anything user-specific (401 without a bearer); the
  gateway does **not** verify the token, it forwards it unchanged — each service
  must verify it (goken). Public routes only for genuinely public data.
- Production routes to Cloud Run services set `upstream_auth: { mode: google_id_token }`
  (the gateway's Google ID token in `X-Serverless-Authorization`); the gateway's
  service account must be in the service's `access.callers`. Dev routes don't.
- `rate_limit: { enabled: true }` on write-heavy or expensive routes.
- Gotifier and Blobster are never routes of a SPA: the backend calls them.

Details and every option: [references/gateway.md](references/gateway.md).

## 3. Scaffold

```sh
SKILL_DIR=<directory of this SKILL.md>
"$SKILL_DIR/scripts/scaffold.sh" --name "Shop" --backend orders --site-host shop.example.com
cd shop && corepack pnpm install && corepack pnpm typecheck
git init && git add -A && git commit -m "feat: scaffold SPA on goserve"   # commit pnpm-lock.yaml too
```

The script is deterministic: it renders `templates/`, drops the backend parts
without `--backend`, refuses non-empty directories (unless `--force`) and fails
if a placeholder is left. Don't hand-copy the templates.

Generated layout: `src/` (React app: `auth/` OIDC, `api/client.ts` fetch with
bearer and error mapping, `api/guser.ts`, pages), `gateway/dev.yaml`,
`gateway/site.prod.yaml`, `docker-compose.yml`, `dev/` (IdP, Postgres, Pub/Sub,
GCS emulator), `Taskfile.yml`, `.github/workflows/release.yml`, `AGENTS.md`.

## 4. Run the dev stack

```sh
gcloud auth configure-docker europe-west1-docker.pkg.dev   # once: stack images
task dev            # http://localhost:8080, login with any username on the mock IdP
task dev:full       # + Blobster, Gotifier, Pub/Sub, GCS emulator, Mailpit
task dev:backend    # + the Go backend from its checkout (hot reload with air)
```

Hot reload = production path: `web` runs `vite build --watch` into `./dist`,
the gateway container serves `./dist` (`spa.mode: local`, no cache). Reload the
page after a change. There is no Vite dev server and no proxy: never add one.
How it works and troubleshooting: [references/dev-stack.md](references/dev-stack.md).

## 5. Build features

- Call APIs only through `useApi()` / `apiFetch()` with paths relative to
  `/api` (`src/api/client.ts`); it adds the user's access token and turns the
  gateway/service error envelopes into `ApiError` (`status`, `code`,
  `retryAfterSeconds` on 429).
- Protect pages with `<RequireAuth>`; read the user with `useAuth()`.
- GUser: first visit → `not_registered` → `POST /me` (see `src/api/guser.ts`
  and the `guser` skill). Prefer the GUser SDK for anything beyond `/me`.
- A new API = new route in both gateway files + its audience in the token
  (dev: `dev/idp/config.json`; prod: ZITADEL scope) + `access.callers` in prod.

Auth details (PKCE, audiences, ZITADEL): [references/auth.md](references/auth.md).
Services of the stack and how to add one: [references/stack-services.md](references/stack-services.md).

## 6. Backend (optional)

Create it with the `go-cloud-run-scaffold` skill (`base_path=/<backend slug>`,
next to the frontend checkout), add goken (`goken` skill), Gotifier/Blobster
clients if needed, and the gateway service account to its `access.callers`. It
is released by its own pipeline (release-please → image → Pulumi).
See [references/backend.md](references/backend.md).

## 7. Release

Tag `vX.Y.Z` → the workflow builds and uploads `gs://<bucket>/<prefix>/<tag>/`,
then promotes it to `latest/` (assets first, `index.html` last). The first time,
paste `gateway/site.prod.yaml` under `sites:` of the goserve deployment config
and `pulumi up` in the goserve repo. See [references/release.md](references/release.md).

## Checklist before saying "done"

- `corepack pnpm typecheck && corepack pnpm build` pass.
- `task dev`: login works, `/api/guser/me` answers (403 `not_registered` then 200),
  a code change shows up after a page reload.
- Every route exists in both `gateway/dev.yaml` and `gateway/site.prod.yaml`.
- No absolute API URLs, no secrets in `.env.*` (they are public), no browser
  calls to Gotifier/Blobster.
