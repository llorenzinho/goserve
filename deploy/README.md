# Deploy to Google Cloud Run with Pulumi + GitHub Actions

The **GitHub Actions tag pipeline** builds the container image and pushes it to
Artifact Registry. **Deployment is manual**: you run `pulumi up` locally
referencing the pushed image by digest (the workflow prints the exact
reference). Pulumi never builds images.

One shared Pulumi program is reused for many projects — each deployment is a
single, viper-managed, validator-checked YAML file under
[`configs/`](configs/).

```
git tag v1.2.3 && git push origin v1.2.3
        │
        ▼
  GitHub Actions                          GCP
  ─────────────────────                    ───
  test (go vet + go test)          .──────► Artifact Registry
  build + push image  ────────────╯        (digest printed)

  pulumi up   (manual, from deploy/) ──────────────────────────► Cloud Run
                (state backend: gs://<bucket>/<prefix>)
```

## Multi-site mode (one service, many hostnames)

When the deployment config lists `sites`, goserve acts as a **multi-tenant
origin**: each hostname serves its own frontend from its own GCS bucket, with
its own gateway routes (and CORS policy) and its own rate-limit budget. Requests are routed
by the `Host` header; unknown hosts get `404`.

```yaml
sites:
  - host: dge.ferroeacciaio.it
    spa:
      mode: gcs
      gcs:
        bucket: cdn-webapps-rto103ls-data
        prefix: dge-ferro-e-acciaio/latest/   # versioned SPA path in the bucket
    gateway:
      routes:
        - prefix: /api/orders
          upstream: https://orders-xyz-ew.a.run.app/v1
          strip_prefix: true
          methods: [GET, POST]
          auth: { required: true }    # bearer token passed through to the upstream
    usage:
      max_requests_per_window: 120
      window: 1m
```

In this mode Pulumi renders the sites into the **app config**, stores it in
Secret Manager and mounts it into the container at
`/app/config/config.yaml` (`GOSERVE_CONFIG`). The buckets must already exist —
Pulumi only grants `storage.objectViewer` to the service account (it never
creates or seeds buckets in multi-site mode). The gateway holds no upstream
credentials: the client's `Authorization` header is passed through and each
upstream validates it.

**DNS**: the service routes on the `Host` header. Domain mappings are chosen
**per site**: set `domain.enabled: true` on a site and Pulumi creates a **Cloud
Run domain mapping** for its host, with a Google-managed TLS certificate. Sites
without it get no mapping (e.g. hosts fronted by Cloudflare or another proxy).
`domain` is a deploy-only key: it is stripped from the rendered app config.

```yaml
sites:
  - host: dge.devskit.net
    domain:
      enabled: true      # Cloud Run domain mapping for this host
  - host: shop.example.com   # no mapping: DNS/proxy handled elsewhere
```

The old global `domains:` block is rejected at load time with a hint to move
it onto the sites.

The mapping requires the domain to be **verified** for the project (Search
Console). Pulumi does **not** touch Cloud DNS — after `pulumi up` read the
records the mappings need and apply them yourself:

```sh
pulumi stack output dns_records -s prod
# { "dge.devskit.net": ["CNAME dge.devskit.net ghs.googlehosted.com."] }
```

Without a domain mapping you can still test the container by sending the
hostname yourself: `curl -H "Host: dge.devskit.net" https://<service>.run.app/`.

Honest note: this is a multi-tenant **origin**, not a CDN (no edge caching).
Add Cloud CDN in front later if you need edge cache.

---

## Prerequisites

- A **GitHub repository** with this code pushed to it (see step 1).
- Go, [Pulumi CLI](https://www.pulumi.com/docs/install/), Docker and the
  `gcloud` CLI for the one-time bootstrap and manual deploys.

---

## Step-by-step GitHub setup

### 1. Put the code on GitHub

If the repo is not on GitHub yet:

```sh
cd <repo-root>
git init -b main
git add .
git commit -m "goserve: server + pulumi deployment"
gh repo create <org>/<repo> --public --source=. --push   # or create on github.com and `git remote add origin ...`
```

### 2. Enable GCP APIs

```sh
PROJECT=<your-gcp-project>
gcloud services enable \
  run.googleapis.com \
  artifactregistry.googleapis.com \
  secretmanager.googleapis.com \
  storage.googleapis.com \
  iamcredentials.googleapis.com \
  --project="$PROJECT"
```

### 3. Create the Workload Identity pool + provider (keyless GitHub auth)

```sh
OWNER=<github-owner>           # user or org
REPO=<github-repo>
PROJECT_NUMBER=$(gcloud projects describe "$PROJECT" --format='value(projectNumber)')

gcloud iam workload-identity-pools create "github-pool" \
  --project="$PROJECT" --location="global" --display-name="GitHub Actions pool" || true

gcloud iam workload-identity-pools providers create-oidc "github-provider" \
  --project="$PROJECT" --location="global" \
  --workload-identity-pool="github-pool" \
  --display-name="GitHub provider" \
  --issuer-uri="https://token.actions.githubusercontent.com" \
  --attribute-mapping="google.subject=assertion.sub,attribute.repository=assertion.repository,attribute.actor=assertion.actor" \
  --attribute-condition="assertion.repository_owner == '$OWNER'" || true

echo "WIF_PROVIDER = projects/$PROJECT_NUMBER/locations/global/workloadIdentityPools/github-pool/providers/github-provider"
```

### 4. Create the deployer service account and bind it to WIF

```sh
SA="github-actions"
gcloud iam service-accounts create "$SA" \
  --project="$PROJECT" --display-name="GitHub Actions deployer" || true
SA_EMAIL="$SA@$PROJECT.iam.gserviceaccount.com"

# The pipeline only builds and pushes images, so the sole access it needs is
# write on the Artifact Registry repository (scoped, not project-wide).
# `$AR_REPOSITORY` / `$GCP_REGION` are the values from step 6.
gcloud artifacts repositories add-iam-policy-binding "$AR_REPOSITORY" \
  --project="$PROJECT" --location="$GCP_REGION" \
  --member="serviceAccount:$SA_EMAIL" \
  --role="roles/artifactregistry.writer" --condition=None --quiet

# Allow GitHub's pool to impersonate the deployer (scoped to this repo).
gcloud iam service-accounts add-iam-policy-binding "$SA_EMAIL" \
  --project="$PROJECT" \
  --role="roles/iam.workloadIdentityUser" \
  --member="principalSet://iam.googleapis.com/projects/$PROJECT_NUMBER/locations/global/workloadIdentityPools/github-pool/attribute.repository/$OWNER/$REPO" \
  --condition=None --quiet

echo "WIF_SERVICE_ACCOUNT = $SA_EMAIL"
```

### 5. Create the Pulumi state bucket

```sh
gsutil mb -p "$PROJECT" -l <region> gs://<your-state-bucket>
echo "PULUMI_STATE_BUCKET = gs://<your-state-bucket>"
```

### 6. Configure GitHub repository variables and secrets

`Settings → Secrets and variables → Actions`:

**Repository variables (`vars`):**

| Variable | Value from | Example |
| --- | --- | --- |
| `GCP_PROJECT` | your GCP project | `webapps-494921` |
| `GCP_REGION` | your region (also the Artifact Registry host) | `europe-west1` |
| `AR_REPOSITORY` | Artifact Registry repository (may already exist) | `personal-projects` |
| `IMAGE_NAME` | image name inside the repository | `gotools` |
| `WIF_PROVIDER` | step 3 output | `projects/12345/locations/global/workloadIdentityPools/github-pool/providers/github-provider` |
| `WIF_SERVICE_ACCOUNT` | step 4 output | `github-actions@my-project.iam.gserviceaccount.com` |

The pipeline only builds and pushes the image, so no repository **secrets** are
required. Deployment runs locally and takes its secrets from `GOSERVE_DEPLOY_*`
environment variables (see [Manual deploy](#manual-deploy-the-normal-path)).

### 7. Create the deployment config

```sh
cp deploy/configs/example.yaml deploy/configs/my-project.yaml
$EDITOR deploy/configs/my-project.yaml   # project, region, service.name, sites/gateway, ...
git add deploy/configs/my-project.yaml && git commit && git push
```

`image.ref` is left empty in the file — the pipeline injects it via
`GOSERVE_DEPLOY_IMAGE_REF`.

### 8. Build the image

```sh
git tag v1.0.0
git push origin v1.0.0
```

The workflow runs `test → build + push` and prints the digest-pinned image
reference in the run summary. Deployment is manual — see the next section.

---

## Configuration reference

All keys are validated with go-playground/validator and laid over with
`GOSERVE_DEPLOY_*` environment variables (`.` → `_`, e.g.
`service.name` → `GOSERVE_DEPLOY_SERVICE_NAME`). The GitHub pipeline supplies
`image.ref` and the secret env vars; everything else comes from the YAML.

| Key | Meaning | Default | Secret? |
| --- | --- | --- | --- |
| `stack` | optional guard: unexpected stack name warns | `""` | |
| `project` | GCP project id | — (required) | |
| `region` | GCP region | — (required) | |
| `image.ref` | full Artifact Registry image reference (e.g. `…/goserve@sha256:…`) | — (required) | |
| `sites` | list of tenant sites (`host` + `spa`/`gateway`/`usage`) — multi-site mode | `[]` | |
| `gateway` | single-site gateway block (`cors` + `routes`), rendered into a mounted config file | `{}` | |
| `sites[].domain.enabled` | create a Cloud Run domain mapping for that site's host (TLS via Google-managed cert); DNS applied by hand | `false` | |
| `service.name` | Cloud Run service name `[a-z][-a-z0-9]*` | `goserve` | |
| `service.min_instances` | min instances — **`0` = scale to zero, no idle cost** | `0` | |
| `service.max_instances` | max instances (≥ min) | `5` | |
| `service.cpu` | CPU limit | `1` | |
| `service.memory` | memory limit | `256Mi` | |
| `service.cpu_idle` | CPU allocated only during requests (throttled); `false` (always allocated) requires ≥ `512Mi` | `true` | |
| `service.public` | allow unauthenticated `https` access | `true` | |
| `service.env` | extra `GOSERVE_*` env vars passed through | `{}` | |
| `spa.mode` | `gcs` \| `proxy` \| `local` (single-site mode) | `gcs` | |
| `spa.bucket` | existing bucket to use (empty = create + seed, single-site only) | `""` | |
| `spa.seed_dir` | directory uploaded into a created bucket | `../dev/sample-spa` | |
| `spa.proxy_url` | required when `spa.mode = proxy` (single-site) | `""` | |
| `usage.strategy` | `ip` \| `cookie` \| `ip-and-cookie` | `ip` | |
| `usage.client_ip_source` | `remote` \| `x_forwarded_for` | `x_forwarded_for` | |
| `secrets.cookie_secret` | rate-limit cookie signing secret (cookie strategies only) | `""` | ✔ |

Secrets go into **Secret Manager**. The cookie secret (cookie strategies only)
is injected as `GOSERVE_USAGE_COOKIE_SECRET` through `secretKeyRef` (version
`latest`, so rotation does not need a redeploy) in single-site mode, and baked
into the mounted config otherwise.

## Manual deploy (the normal path)

The image is built and pushed by CI; deploy it by running Pulumi locally with
the digest the workflow printed. `GOSERVE_DEPLOY_CONFIG` is resolved relative to
`deploy/` (the Pulumi project directory), so use `configs/<name>.yaml`.

If the config already pins `image.ref` (as `configs/prod.yaml` does), the
`GOSERVE_DEPLOY_IMAGE_REF` line is optional — it only overrides the file.

```sh
cd deploy
export PULUMI_CONFIG_PASSPHRASE="<your passphrase>"      # saved once, reused
pulumi login gs://<state-bucket>/<prefix>
pulumi stack init prod                                   # first time only

export GOSERVE_DEPLOY_CONFIG=configs/prod.yaml
export GOSERVE_DEPLOY_IMAGE_REF="europe-west1-docker.pkg.dev/webapps-494921/personal-projects/gotools@sha256:<digest>"  # optional override
export GOSERVE_DEPLOY_SECRETS_COOKIE_SECRET="$(openssl rand -hex 32)"   # cookie strategies only

pulumi up -s prod --yes
pulumi stack output url -s prod
```

Or via the Taskfile from the repo root (the deploy tasks run `pulumi` inside
`deploy/`, so the config path is still relative to `deploy/`). The tasks load
`deploy/.env.local` automatically and default `GOSERVE_DEPLOY_CONFIG` to
`configs/<stack>.yaml`, so `.env.local` only needs the passphrase (plus any
secret the config uses):

```sh
task deploy:preview STACK=prod
task deploy:up      STACK=prod
```

Explicit environment variables still win over `.env.local`, which is handy for a
one-off config or an image override:

```sh
GOSERVE_DEPLOY_CONFIG=configs/staging.yaml task deploy:up STACK=staging
```

> `deploy/.env.local` is gitignored and loaded for the deploy tasks only. Its
> values override the YAML, so keep it to secrets and the passphrase: a stale
> `GOSERVE_DEPLOY_IMAGE_REF` there would silently pin an old image.

To build and push an image manually (e.g. to test before wiring CI):

```sh
docker build --target runtime \
  -t europe-west1-docker.pkg.dev/webapps-494921/personal-projects/gotools:<tag> .
docker push europe-west1-docker.pkg.dev/webapps-494921/personal-projects/gotools:<tag>
```

## What gets deployed

- Secret Manager secrets + `secretAccessor` grants
- Cloud Run service account (`logging.logWriter`, `artifactregistry.reader`,
  `storage.objectViewer`, `secretmanager.secretAccessor`)
- GCS bucket (created + seeded when `spa.bucket` is empty) with `objectViewer`
- Cloud Run v2 service: digest-pinned image, port 8080, `GOSERVE_*` env,
  `min_instances = 0` (scale to zero), `INGRESS_TRAFFIC_ALL`
- Cloud Run domain mapping for each site with `domain.enabled = true` (the
  required DNS records are exported as `dns_records`)
- `roles/run.invoker` for `allUsers` when `service.public = true`

Outputs: `url`, `image`, `dns_records` and `service_account` — the gateway's
identity. Add `service_account` to `access.callers` of every Cloud Run service
a route reaches with `upstream_auth: { mode: google_id_token }`.

The Artifact Registry repository is created idempotently by the CI pipeline
(not by Pulumi).

## Updating assets without redeploying

With `spa.mode = gcs` the deployed SPA is served from the bucket. Push new
assets straight into the bucket — no image rebuild or pipeline run needed:

```sh
gsutil rsync -r dev/sample-spa gs://<bucket>/
```