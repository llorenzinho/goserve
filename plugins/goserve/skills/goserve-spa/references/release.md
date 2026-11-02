# Release

## SPA (this repository)

```
git tag v1.2.0 && git push origin v1.2.0
  └─ .github/workflows/release.yml
       pnpm build (.env.production + GitHub environment "production" vars)
       gcloud storage rsync dist gs://<bucket>/<prefix>/v1.2.0/        immutable history
       promote: assets → gs://<bucket>/<prefix>/latest/, then index.html last
```

goserve serves `latest/`: `index.html` is revalidated on every load, hashed
assets are cached for a year — the release is live as soon as `index.html` is
copied, and old tabs keep working (old assets are never deleted).

Rollback: `task release:rollback VERSION=v1.1.0` (same promotion from the old
version), or re-run the workflow on the old tag.

### One-time setup

- Repository variables: `GCS_BUCKET`, `GCS_PREFIX`, `WIF_PROVIDER`,
  `WIF_SERVICE_ACCOUNT` (and `GCP_PROJECT` for reference). The service
  account needs `roles/storage.objectAdmin` on the bucket (or on the prefix
  with IAM conditions). WIF: same pool as the other repos (`github-ci`), one
  provider per repository restricted to it (see go-cloud-run-template's
  `setup_wif`).
- GitHub environment `production`: `VITE_OIDC_ISSUER`, `VITE_OIDC_CLIENT_ID`,
  `VITE_OIDC_SCOPE` (optional: `.env.production` is the fallback).
- Commit `pnpm-lock.yaml` (the workflow installs with `--frozen-lockfile`).

## Gateway site (goserve repository)

Once, and whenever routes change:

1. Paste `gateway/site.prod.yaml` under `sites:` of
   `goserve/deploy/configs/<stack>.yaml` (fill the CHANGE-ME URLs).
2. `task deploy:preview STACK=<stack>` then `task deploy:up STACK=<stack>` in goserve.
3. `pulumi stack output service_account` → add it to `access.callers` of GUser
   and of the backend (their deploy configs), and deploy them.
4. `pulumi stack output dns_records` → create the records (DNS is manual);
   the managed certificate is issued once DNS resolves.

goserve needs a version with `upstream_auth` support (see goserve's
`deploy/configs/<stack>.yaml` `image.ref`).

## Backend

Its own pipeline (go-cloud-run-template): merge the release-please PR → image →
`task deploy:up STACK=<stack>` in the backend repo.
