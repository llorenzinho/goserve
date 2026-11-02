#!/usr/bin/env bash
# Renders the goserve SPA templates into a directory.
#
#   scaffold.sh --name "Shop" [--slug shop] [--dir ./shop] [options]
#
# Options (defaults in brackets):
#   --name NAME            human name of the app (required)
#   --slug SLUG            [from name] lower-kebab, 2-30 chars
#   --dir DIR              [./<slug>] output directory; must be empty unless --force
#   --site-host HOST       [<slug>.example.com] production hostname
#   --bucket BUCKET        [cdn-webapps-rto103ls-data] GCS bucket of the SPA builds
#   --prefix PREFIX        [<slug>] path of the app inside the bucket
#   --oidc-issuer URL      [https://CHANGE-ME.zitadel.cloud] production issuer
#   --oidc-client-id ID    [CHANGE-ME] production client id of the SPA (PKCE, public)
#   --oidc-scope SCOPE     [openid profile email] production scopes (ZITADEL: add
#                          urn:zitadel:iam:org:project:id:<id>:aud per API project)
#   --guser-url URL        [https://guser-CHANGE-ME.a.run.app] GUser Cloud Run URL
#   --backend SLUG         app API slug (go-cloud-run-template base_path /<slug>); omit for none
#   --backend-url URL      [https://<backend>-CHANGE-ME.a.run.app] backend Cloud Run URL
#   --backend-dir DIR      [<backend>] backend checkout, relative to the parent of --dir
#   --goserve-image IMAGE  [europe-west1-docker.pkg.dev/webapps-494921/personal-projects/goserve:v0.2.0]
#   --guser-image IMAGE    [europe-west1-docker.pkg.dev/webapps-494921/personal-projects/guser:v1.0.0]
#   --force                write into a non-empty directory (existing files are overwritten)
#
# Prints the values it used; values still containing CHANGE-ME must be set
# before the first release.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
templates="$(cd "$here/../templates" && pwd)"

command -v python3 >/dev/null || { echo "scaffold: python3 is required" >&2; exit 1; }

exec python3 - "$templates" "$@" <<'PY'
import argparse, os, re, shutil, sys

templates = sys.argv[1]
p = argparse.ArgumentParser(prog="scaffold.sh")
p.add_argument("--name", required=True)
p.add_argument("--slug")
p.add_argument("--dir")
p.add_argument("--site-host")
p.add_argument("--bucket", default="cdn-webapps-rto103ls-data")
p.add_argument("--prefix")
p.add_argument("--oidc-issuer", default="https://CHANGE-ME.zitadel.cloud")
p.add_argument("--oidc-client-id", default="CHANGE-ME")
p.add_argument("--oidc-scope", default="openid profile email")
p.add_argument("--guser-url", default="https://guser-CHANGE-ME.a.run.app")
p.add_argument("--backend")
p.add_argument("--backend-url")
p.add_argument("--backend-dir")
p.add_argument("--goserve-image", default="europe-west1-docker.pkg.dev/webapps-494921/personal-projects/goserve:v0.2.0")
p.add_argument("--guser-image", default="europe-west1-docker.pkg.dev/webapps-494921/personal-projects/guser:v1.0.0")
p.add_argument("--force", action="store_true")
a = p.parse_args(sys.argv[2:])

def die(msg):
    print(f"scaffold: {msg}", file=sys.stderr)
    sys.exit(1)

slug_re = re.compile(r"^[a-z][a-z0-9-]{0,28}[a-z0-9]$")
slug = a.slug or re.sub(r"[^a-z0-9]+", "-", a.name.lower()).strip("-")
if not slug_re.match(slug):
    die(f"invalid slug {slug!r}: lower-kebab, 2-30 chars, starting with a letter")
if a.backend and not slug_re.match(a.backend):
    die(f"invalid backend slug {a.backend!r}")
if a.backend == "guser":
    die("backend slug 'guser' clashes with the /api/guser route")
host = (a.site_host or f"{slug}.example.com").lower()
if not re.match(r"^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$", host):
    die(f"invalid site host {host!r}")
for flag, url in (("--oidc-issuer", a.oidc_issuer), ("--guser-url", a.guser_url), ("--backend-url", a.backend_url)):
    if url and not re.match(r"^https?://[^/\s]+(/\S*)?$", url):
        die(f"{flag}: {url!r} is not an absolute http(s) URL")
for flag, url in (("--guser-url", a.guser_url), ("--backend-url", a.backend_url)):
    if url and url.rstrip("/") != url:
        die(f"{flag}: no trailing slash")

backend = a.backend or ""
values = {
    "APP_NAME": a.name,
    "APP_SLUG": slug,
    "SITE_HOST": host,
    "GCS_BUCKET": a.bucket,
    "GCS_PREFIX": (a.prefix or slug).strip("/"),
    "OIDC_ISSUER": a.oidc_issuer.rstrip("/"),
    "OIDC_CLIENT_ID": a.oidc_client_id,
    "OIDC_SCOPE": a.oidc_scope,
    "GUSER_URL": a.guser_url,
    "GOSERVE_IMAGE": a.goserve_image,
    "GUSER_IMAGE": a.guser_image,
    "BACKEND_SLUG": backend,
    "BACKEND_URL": a.backend_url or (f"https://{backend}-CHANGE-ME.a.run.app" if backend else ""),
    "BACKEND_DIR": a.backend_dir or backend,
    "BACKEND_DB": backend.replace("-", "_"),
    "BACKEND_ENV_PREFIX": backend.upper().replace("-", "_"),
    "IDP_AUDIENCES": ", ".join(f'"{x}"' for x in ["guser"] + ([backend] if backend else [])),
}
features = {"backend": bool(backend)}

out = os.path.abspath(a.dir or slug)
if os.path.exists(out) and os.listdir(out) and not a.force:
    die(f"{out} is not empty (use --force to write into it)")

placeholder = re.compile(r"__([A-Z][A-Z0-9_]*?)__(?=[^A-Z0-9]|_[A-Z]|$)")
marker = re.compile(r"@(\w+):(begin|end)")

def render(text, path):
    lines, skip = [], []
    for line in text.splitlines(keepends=True):
        m = marker.search(line)
        if m:
            feat, edge = m.groups()
            if feat not in features:
                die(f"{path}: unknown block @{feat}")
            if edge == "begin":
                skip.append(not features[feat])
            else:
                skip.pop()
            continue
        if not any(skip):
            lines.append(line)
    if skip:
        die(f"{path}: unterminated block")
    text = "".join(lines)
    def sub(m):
        key = m.group(1)
        if key not in values:
            die(f"{path}: unknown placeholder __{key}__")
        return values[key]
    return placeholder.sub(sub, text)

def dest_name(name):
    return "." + name[len("dot."):] if name.startswith("dot.") else name

skip_files = set() if backend else {os.path.join("src", "pages", "Items.tsx")}
written = []
for root, dirs, files in os.walk(templates):
    rel_root = os.path.relpath(root, templates)
    target_root = os.path.join(out, *[dest_name(part) for part in rel_root.split(os.sep) if part != "."])
    os.makedirs(target_root, exist_ok=True)
    for f in files:
        rel = os.path.normpath(os.path.join(rel_root, f))
        if rel in skip_files:
            continue
        src, dst = os.path.join(root, f), os.path.join(target_root, dest_name(f))
        with open(src, encoding="utf-8") as fh:
            text = fh.read()
        with open(dst, "w", encoding="utf-8") as fh:
            fh.write(render(text, rel))
        shutil.copymode(src, dst)
        written.append(dst)

left = []
for path in written:
    with open(path, encoding="utf-8") as fh:
        if re.search(r"__[A-Z][A-Z0-9_]+__", fh.read()):
            left.append(os.path.relpath(path, out))
if left:
    die("unrendered placeholders in: " + ", ".join(sorted(left)))

print(f"scaffolded {len(written)} files into {out}")
for k in ("APP_NAME", "APP_SLUG", "SITE_HOST", "GCS_BUCKET", "GCS_PREFIX", "OIDC_ISSUER",
          "OIDC_CLIENT_ID", "OIDC_SCOPE", "GUSER_URL", "BACKEND_SLUG", "BACKEND_URL", "BACKEND_DIR",
          "GOSERVE_IMAGE", "GUSER_IMAGE"):
    v = values[k]
    if v:
        print(f"  {k.lower():16} {v}{'   <- set before the first release' if 'CHANGE-ME' in v else ''}")
PY
