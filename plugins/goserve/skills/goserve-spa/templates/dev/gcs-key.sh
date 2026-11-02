#!/usr/bin/env bash
# Generates dev/gcs/sa.json: a throw-away service account key that lets
# Blobster sign URLs against the local GCS emulator (fake-gcs-server does not
# verify signatures). It is not a real Google identity, grants access to
# nothing and is git-ignored. Same as GUser's scripts/dev-gcs-key.sh.
set -euo pipefail

OUT="${1:-$(cd "$(dirname "$0")" && pwd)/gcs/sa.json}"
[ -f "$OUT" ] && exit 0
command -v openssl >/dev/null || { echo "openssl is required" >&2; exit 1; }

key="$(openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 2>/dev/null)"
python3 - "$OUT" "$key" <<'PY'
import json, sys
out, key = sys.argv[1], sys.argv[2]
json.dump({
    "type": "service_account",
    "project_id": "guser-dev",
    "private_key_id": "local-dev",
    "private_key": key + "\n",
    "client_email": "blobster-dev@guser-dev.iam.gserviceaccount.com",
    "client_id": "0",
    "token_uri": "https://oauth2.googleapis.com/token",
}, open(out, "w"), indent=2)
PY
chmod 0644 "$OUT"
echo "generated $OUT (local emulator only)"
