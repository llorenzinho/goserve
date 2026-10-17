# Deploy to Google Cloud Run with Pulumi + GitHub Actions

The **GitHub Actions tag pipeline** builds the container image and pushes it to
Artifact Registry; **Pulumi** then deploys Cloud Run referencing the pushed
image by digest. Pulumi never builds images.

One shared Pulumi program is reused for many projects — each deployment is a
single, viper-managed, validator-checked YAML file under
[`configs/`](configs/).

```
git tag v1.2.3 && git push origin v1.2.3
        │
        ▼
  GitHub Actions                          GCP
  ─────────────────────                    ───
  test (go vet + go test)          .──────► Artifact Registry ─┐
  build + push image  ────────────╯        (digest pinned)     │
  run `pulumi up` ─────────────────────────────────────────────► Cloud Run
                (state backend: gs://<bucket>)
```

## Multi-site mode (one service, many hostnames)

When the deployment config lists `sites`, goserve acts as a **multi-tenant
origin**: each hostname serves its own frontend from its own GCS bucket, with
its own notification channel and its own rate-limit budget. Requests are routed
by the `Host` header; unknown hosts get `404`.

```yaml
sites:
  - host: dge.ferroeacciaio.it
    spa:
      mode: gcs
      gcs:
        bucket: cdn-webapps-rto103ls-data
        prefix: dge-ferro-e-acciaio/latest/   # versioned SPA path in the bucket
    notify:
      channel: email                          # log | email | telegram | whatsapp
      email:
        adapter: resend
        from: "dge <no-reply@dge.ferroeacciaio.it>"
    usage:
      max_sends_per_window: 50
      max_recipients_per_request: 10
      window: 1h
```

In this mode Pulumi renders the sites into the **app config**, stores it in
Secret Manager and mounts it into the container at
`/app/config/config.yaml` (`GOSERVE_CONFIG`). The buckets must already exist —
Pulumi only grants `storage.objectViewer` to the service account (it never
creates or seeds buckets in multi-site mode). Each site's channel secret (Resend
API key, Telegram bot token or WhatsApp token) is injected into the rendered
config from the `secrets` block.

**DNS**: the service routes on the `Host` header. Point your DNS (directly,
through Cloudflare, or via a Cloud Run domain mapping managed outside this
repo) at the Cloud Run URL so the original hostname reaches the container.
Without a custom hostname you can test with `curl -H "Host: dge.ferroeacciaio.it" https://<service>.run.app/`.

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

The repo is not a git repository yet:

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

# Roles the pipeline needs (Pulumi creates resources and grants IAM).
for role in \
  roles/run.admin \
  roles/artifactregistry.admin \
  roles/secretmanager.admin \
  roles/storage.admin \
  roles/iam.serviceAccountAdmin \
  roles/iam.serviceAccountUser \
  roles/logging.logWriter \
  roles/resourcemanager.projectIamAdmin \
  roles/serviceusage.serviceUsageAdmin; do
  gcloud projects add-iam-policy-binding "$PROJECT" \
    --member="serviceAccount:$SA_EMAIL" --role="$role" --condition=None --quiet
done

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
| `GCP_PROJECT` | step 2 | `my-project` |
| `GCP_REGION` | your region | `europe-west1` |
| `AR_REPOSITORY` | your choice | `goserve` |
| `WIF_PROVIDER` | step 3 output | `projects/12345/locations/global/workloadIdentityPools/github-pool/providers/github-provider` |
| `WIF_SERVICE_ACCOUNT` | step 4 output | `github-actions@my-project.iam.gserviceaccount.com` |
| `PULUMI_STATE_BUCKET` | step 5 | `my-pulumi-state` (no `gs://` prefix) |
| `PULUMI_STACK` | stack name | `prod` |
| `DEPLOY_CONFIG_NAME` | deployment file | `my-project` |

**Repository secrets (`secrets`):**

| Secret | Value |
| --- | --- |
| `COOKIE_SECRET` | `openssl rand -hex 32` |
| `RESEND_API_KEY` | `re_...` |
| `PULUMI_CONFIG_PASSPHRASE` | `openssl rand -hex 32` (encrypts the empty pulumi stack config) |

### 7. Create the deployment config

```sh
cp deploy/configs/example.yaml deploy/configs/my-project.yaml
$EDITOR deploy/configs/my-project.yaml   # project, region, service.name, notify.email.from, ...
git add deploy/configs/my-project.yaml && git commit && git push
```

`image.ref` is left empty in the file — the pipeline injects it via
`GOSERVE_DEPLOY_IMAGE_REF`.

### 8. Release

```sh
git tag v1.0.0
git push origin v1.0.0
```

The workflow runs `test → build + push → pulumi up`. The service URL and image
digest are printed as Pulumi outputs; you can also see them with:

```sh
cd deploy && pulumi stack output url -s <stack>
```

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
| `sites` | list of tenant sites (`host` + `spa`/`notify`/`usage`) — multi-site mode | `[]` | |
| `service.name` | Cloud Run service name `[a-z][-a-z0-9]*` | `goserve` | |
| `service.min_instances` | min instances — **`0` = scale to zero, no idle cost** | `0` | |
| `service.max_instances` | max instances (≥ min) | `5` | |
| `service.cpu` | CPU limit | `1` | |
| `service.memory` | memory limit | `256Mi` | |
| `service.public` | allow unauthenticated `https` access | `true` | |
| `service.env` | extra `GOSERVE_*` env vars passed through | `{}` | |
| `spa.mode` | `gcs` \| `proxy` \| `local` (single-site mode) | `gcs` | |
| `spa.bucket` | existing bucket to use (empty = create + seed, single-site only) | `""` | |
| `spa.seed_dir` | directory uploaded into a created bucket | `../dev/sample-spa` | |
| `spa.proxy_url` | required when `spa.mode = proxy` (single-site) | `""` | |
| `notify.channel` | `log` \| `email` (single-site mode) | `email` | |
| `notify.email.adapter` | `resend` \| `smtp` \| `log` (single-site email) | `resend` | |
| `notify.email.from` | sender address (single-site email channel) | `""` | |
| `usage.client_ip_source` | `remote` \| `x_forwarded_for` | `x_forwarded_for` | |
| `secrets.cookie_secret` | rate-limit cookie signing secret | — (required) | ✔ |
| `secrets.resend_api_key` | required when any site uses `resend` | `""` | ✔ |
| `secrets.telegram_bot_token` | required when any site uses `telegram` | `""` | ✔ |
| `secrets.whatsapp_token` | required when any site uses `whatsapp` | `""` | ✔ |

Secrets go into **Secret Manager** and are injected into Cloud Run as
`GOSERVE_USAGE_COOKIE_SECRET` / `GOSERVE_NOTIFY_EMAIL_RESEND_API_KEY` through
`secretKeyRef` (version `latest`, so rotation does not need a redeploy) in
single-site mode; in multi-site mode they are baked into the mounted config.

## Manual deploys (without CI)

Set the image reference and secrets, then run Pulumi directly:

```sh
cd deploy
export GOSERVE_DEPLOY_CONFIG=configs/my-project.yaml
export GOSERVE_DEPLOY_IMAGE_REF="europe-west1-docker.pkg.dev/<project>/goserve/goserve:latest"
export GOSERVE_DEPLOY_SECRETS_COOKIE_SECRET="$(openssl rand -hex 32)"
export GOSERVE_DEPLOY_SECRETS_RESEND_API_KEY="re_..."
pulumi login gs://<state-bucket>
pulumi up -s <stack>
```

Or use the Taskfile wrapper from the repo root:

```sh
GOSERVE_DEPLOY_CONFIG=deploy/configs/my-project.yaml task deploy:preview STACK=prod
GOSERVE_DEPLOY_CONFIG=deploy/configs/my-project.yaml task deploy:up     STACK=prod
```

To build and push an image manually (e.g. for a manual deploy):

```sh
docker build --target runtime -t europe-west1-docker.pkg.dev/<project>/goserve/goserve:<tag> .
docker push europe-west1-docker.pkg.dev/<project>/goserve/goserve:<tag>
```

## What gets deployed

- Secret Manager secrets + `secretAccessor` grants
- Cloud Run service account (`logging.logWriter`, `storage.objectViewer`,
  `secretmanager.secretAccessor`)
- GCS bucket (created + seeded when `spa.bucket` is empty) with `objectViewer`
- Cloud Run v2 service: digest-pinned image, port 8080, `GOSERVE_*` env,
  `min_instances = 0` (scale to zero), `INGRESS_TRAFFIC_ALL`
- `roles/run.invoker` for `allUsers` when `service.public = true`

The Artifact Registry repository is created idempotently by the CI pipeline
(not by Pulumi).

## Updating assets without redeploying

With `spa.mode = gcs` the deployed SPA is served from the bucket. Push new
assets straight into the bucket — no image rebuild or pipeline run needed:

```sh
gsutil rsync -r dev/sample-spa gs://<bucket>/
```