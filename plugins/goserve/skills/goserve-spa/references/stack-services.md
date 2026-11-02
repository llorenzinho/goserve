# Services of the stack

| Service | From the SPA? | Gateway route | Skill |
| --- | --- | --- | --- |
| GUser — users, organizations, memberships, preferences | yes | `/api/guser` → `/guser/v1` | `guser` |
| App backend (go-cloud-run-template) | yes | `/api/<slug>` → `/<slug>/v1` | `go-cloud-run-scaffold`, `goken` |
| Gotifier — email/Telegram/WhatsApp/SMS | **no** (backend only: senders, cost, abuse) | none | `gotifier-client` |
| Blobster — files | **no** direct calls; the backend (or GUser for avatars/logos) returns signed URLs the browser follows | none | `blobster-client` |

## GUser from the SPA

- Base URL `"/api/guser"` (relative). `src/api/guser.ts` covers `/me`; for the
  rest use the GUser TypeScript SDK as the `guser` skill shows
  (`newConfiguration({ baseUrl: "/api/guser", token: () => auth.user?.access_token })`).
  The SDK is not on the public npm registry yet: vendor it or install from the
  GUser repository (`sdk/typescript`) until it is published.
- First visit → 403 `not_registered` → `POST /me` with the email (Profile page).
- Organization-scoped calls are always under `/organizations/{id}/…`; roles
  `owner`/`admin`/`member` are GUser data, your app's permissions are yours.
- Avatars/logos: GUser returns signed Blobster URLs; the browser downloads them
  directly (dev: `localhost:4443`, profile `full`).

## Adding another upstream

1. Route in `gateway/dev.yaml` (compose service URL) and `gateway/site.prod.yaml`
   (Cloud Run URL + `upstream_auth: { mode: google_id_token }`).
2. Service in `docker-compose.yml` (image or build), on the compose network only
   (no host port), configured with the dev issuer/JWKS trick
   (`…ISSUER=http://localhost:8090/<slug>`, `…JWKS_URL=http://idp:8080/<slug>/jwks`).
3. Its audience in `dev/idp/config.json` and in `VITE_OIDC_SCOPE`.
4. Production: gateway service account in its `access.callers`.
