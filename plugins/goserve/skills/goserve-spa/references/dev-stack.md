# Development stack

`docker-compose.yml` reproduces production on one machine. Everything goes
through the gateway on http://localhost:8080; services have no host ports.

| Service | Profile | Role |
| --- | --- | --- |
| `web` | default | `vite build --watch --mode development` → `./dist` (runs as your UID) |
| `gateway` | default | goserve image, `gateway/dev.yaml`, serves `./dist`, forwards `/api/*` |
| `idp` | default | mock OIDC provider on :8090, interactive login + PKCE |
| `postgres` | default | one Postgres; `dev/postgres/init.sql` creates the other databases |
| `guser` | default | GUser behind `/api/guser` (Blobster/Gotifier/Pub/Sub off unless `full`) |
| `pubsub`, `pubsub-init`, `gcs`, `mailpit`, `blobster`, `gotifier` | `full` | GUser events, emails (Mailpit :8025), avatars |
| `backend` | `backend` | the app's Go API from `${BACKEND_DIR:-../<backend>}`, air hot reload |

Tasks: `task dev`, `task dev:full` (sets `STACK_FULL=true`: GUser enables its
integrations), `task dev:backend`, `task dev:down`, `task dev:reset` (drops
volumes; reruns `init.sql`), `task dev:pull`.

## Hot reload

1. Edit `src/…` → `web` rebuilds `dist/` (hashed bundles under `assets/`).
2. The gateway reads `dist/` on every request (`cache_ttl: 0s`): `index.html`
   is `no-cache`, bundles are immutable and change name on every build.
3. Reload the page. It is the same code path as production (only the SPA
   backend differs: local dir vs GCS bucket).

No Vite dev server, no proxy, no HMR: by design, so routing, headers, auth and
caching behave like production.

## Dev identity provider

`ghcr.io/navikt/mock-oauth2-server`, issuer `http://localhost:8090/<slug>`,
client id `<slug>-spa`, any username (it becomes `sub`), optional claims JSON in
the login form (e.g. `{"email":"a@b.c","name":"Alice"}`). `dev/idp/config.json`
sets `aud` of every token: add the audience of each API you call.

Services validate tokens issued for `http://localhost:8090/…` (the URL the
browser sees) but fetch keys through the compose network:
`<PREFIX>_SECURITY_AUTHENTICATION_OIDC_ISSUER=http://localhost:8090/<slug>`,
`…_JWKS_URL=http://idp:8080/<slug>/jwks`.

Token for curl (same PKCE flow as the SPA, `dev/token.sh`):
```sh
TOKEN=$(task dev:token USER=alice)        # or: dev/token.sh alice
curl -H "Authorization: Bearer $TOKEN" localhost:8080/api/guser/me
```

## Troubleshooting

| Symptom | Cause / fix |
| --- | --- |
| `pull access denied` on goserve/guser/blobster/gotifier | `gcloud auth configure-docker europe-west1-docker.pkg.dev`; or set `GOSERVE_IMAGE`/`GUSER_IMAGE` to a local tag |
| `/api/guser/me` → 404 `route not found` | GUser image without `/me` (it arrived after v1.0.0): use a newer image (`GUSER_IMAGE=…`) |
| 502 index document unavailable | first build not finished (`docker compose logs web`) |
| `dist/` owned by root, vite cannot write | it was created by compose: `sudo rm -rf dist && mkdir dist` (task dev creates it first) |
| pnpm "Aborted removal of modules directory" | node_modules from another store: keep `.npmrc` (`store-dir=.pnpm-store`) and run `task install` |
| 401 `unauthenticated` from a service | token audience: add it to `dev/idp/config.json`, `docker compose restart idp`, log in again |
| Port 8080/8090 busy | another stack running; `task dev:down` there |
