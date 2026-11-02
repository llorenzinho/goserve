# __APP_NAME__ — agent notes

- React SPA (Vite, React Router, TanStack Query, react-oidc-context) served by
  goserve. There is no Vite dev server: `task dev` builds in watch mode and the
  gateway serves `dist/`. Never add a dev proxy or absolute API URLs.
- APIs: only through `useApi()` / `apiFetch()` (`src/api/client.ts`) with paths
  relative to `/api`. A new upstream needs a route in BOTH `gateway/dev.yaml`
  and `gateway/site.prod.yaml` (prefixes must not be nested, never under the
  SPA's own routes).
- Auth: OIDC code + PKCE; the access token audiences must include every API
  called (dev: `dev/idp/config.json`; prod: ZITADEL project scopes in
  `VITE_OIDC_SCOPE`). The gateway only checks the token is present.
- Browser code never calls Gotifier or Blobster: the backend does.
- Skills: `goserve-spa` (this layout), `guser` (GUser API/SDK), `goken`
  (backend auth, ZITADEL), `go-cloud-run-scaffold` (new backend),
  `gotifier-client` / `blobster-client` (backend integrations).
