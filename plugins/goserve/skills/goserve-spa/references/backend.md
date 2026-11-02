# The app's Go backend (optional)

The app's own API is a separate repository generated from
`go-cloud-run-template` (gin, Postgres/sqlc, Pulumi deploy, IAM-only Cloud Run).
It has its own release pipeline: release-please → image in Artifact Registry →
`task deploy:up` in its repo.

## Create it

Use the `go-cloud-run-scaffold` skill, next to the frontend checkout:

- `project_slug` = the `--backend` slug of the SPA scaffold;
- `base_path` = `/<slug>` (the gateway route forwards `/api/<slug>/*` to `/<slug>/v1/*`).

Then, in the backend repo:

1. **Auth**: add goken (`goken` skill) — verify the users' access tokens
   (issuer, audience = the backend project id in ZITADEL, `<slug>` in dev).
   The gateway does not verify them.
2. **Integrations**: Gotifier (`gotifier-client`), Blobster (`blobster-client`),
   GUser (`guser` skill, Go SDK; act for the user with its token).
3. **Callers**: add the gateway service account
   (`pulumi stack output service_account` in goserve/deploy) to
   `access.callers` of its deploy config (`roles/run.invoker`).

## Run it in the SPA dev stack

```sh
task dev:backend      # builds ${BACKEND_DIR:-../<slug>} (target dev, air) as compose service "backend"
```

The compose service gets `<PREFIX>_DB_URL` (database `<slug_with_underscores>`
in the shared Postgres, created by `dev/postgres/init.sql` — `task dev:reset`
if the volume predates it) and the goken settings for the dev IdP. Private Go
modules use `GH_TOKEN` (`gh auth token`).

The SPA calls it with `useApi()` on `/<slug>/…` (example: `src/pages/Items.tsx`
for the template's `items` resource).

## Contract changes

Keep the backend's OpenAPI / handlers and the SPA types in sync; the gateway
route needs no change unless the base path or methods change.
