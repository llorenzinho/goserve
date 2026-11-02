# Authentication

```
SPA ──(code + PKCE)──▶ IdP (ZITADEL | dev mock)      access token: aud = every API called
SPA ──Authorization: Bearer <access token>──▶ goserve ──same header, unchanged──▶ service (verifies: goken)
                                               └─ prod: + X-Serverless-Authorization (gateway ID token, Cloud Run IAM)
```

- The SPA is a **public client**: authorization code + PKCE, no client secret,
  tokens in `sessionStorage` (`src/auth/AuthProvider.tsx`, react-oidc-context /
  oidc-client-ts), silent renew on.
- Send the **access token**, never the ID token, to `/api/*` (`useApi()` does).
- The gateway only checks that a bearer token is present on `auth.required`
  routes. Every service verifies signature, issuer, audience and expiry itself
  (Go services: goken, see the `goken` skill). Identity comes from the token
  only: never send user ids in headers.

## Audiences

Each service accepts tokens whose `aud` contains its own audience. The SPA's
token must therefore carry the audience of **every API it calls**:

| | How |
| --- | --- |
| dev | `dev/idp/config.json` → `tokenCallbacks[].requestMappings[].claims.aud` (e.g. `["guser", "orders"]`); `docker compose restart idp`, log in again |
| ZITADEL | one scope per API project in `VITE_OIDC_SCOPE`: `urn:zitadel:iam:org:project:id:<project id>:aud`; roles with `urn:zitadel:iam:org:projects:roles` |

GUser's audience: its ZITADEL project id in production, `guser` in dev.

## ZITADEL setup (production)

1. Each API (GUser, the app backend) is a ZITADEL **project**; its id is the
   audience the service is configured with (goken `security.authentication`).
2. The SPA is an **application of type User Agent** (PKCE, no secret) in the
   app's project. Redirect URIs: `https://<site-host>/auth/callback`;
   post-logout: `https://<site-host>/`. Dev uses the mock IdP, so no
   localhost URIs are needed in ZITADEL.
3. Grant the SPA's project access to the API projects (project grants) if
   they live in different projects, and put their ids in `VITE_OIDC_SCOPE`:
   ```
   openid profile email urn:zitadel:iam:org:project:id:<guser project id>:aud urn:zitadel:iam:org:project:id:<backend project id>:aud
   ```
4. Build-time values: `.env.production` or the GitHub environment
   `production` variables `VITE_OIDC_ISSUER`, `VITE_OIDC_CLIENT_ID`,
   `VITE_OIDC_SCOPE` (public values, not secrets).

## Common failures

| Symptom | Fix |
| --- | --- |
| Loop on `/auth/callback` | redirect URI mismatch, or `VITE_OIDC_ISSUER` with a trailing slash |
| 401 `unauthenticated` from a service | missing audience (scope / dev config), expired token, wrong issuer configured in the service |
| 403 `not_registered` (GUser) | expected on first visit: `POST /me` (Profile page) |
| CORS error on the IdP token endpoint | the IdP must allow the site origin (ZITADEL does for User Agent apps; the mock IdP does) |
