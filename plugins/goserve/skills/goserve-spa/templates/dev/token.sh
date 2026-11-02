#!/usr/bin/env bash
# Prints an access token of the dev IdP for USER, obtained like the SPA does
# (authorization code + PKCE), to call the gateway with curl:
#
#   curl -H "Authorization: Bearer $(dev/token.sh alice)" localhost:8080/api/guser/me
set -euo pipefail

user="${1:-alice}"
idp="${IDP_URL:-http://localhost:8090}/__APP_SLUG__"
client="__APP_SLUG__-spa"
redirect="http://localhost:8080/auth/callback"

read -r verifier challenge < <(python3 -c '
import base64, hashlib, secrets
v = secrets.token_urlsafe(48)
c = base64.urlsafe_b64encode(hashlib.sha256(v.encode()).digest()).rstrip(b"=").decode()
print(v, c)')

location=$(curl -sf -o /dev/null -w '%{redirect_url}' -X POST \
  "$idp/authorize?client_id=$client&response_type=code&redirect_uri=$redirect&scope=openid+profile+email&state=cli&code_challenge=$challenge&code_challenge_method=S256" \
  --data-urlencode "username=$user" \
  --data-urlencode "claims={\"email\":\"$user@example.com\",\"name\":\"$user\"}")
code=$(sed -n 's/.*[?&]code=\([^&]*\).*/\1/p' <<<"$location")
[ -n "$code" ] || { echo "token.sh: no authorization code from $idp (is the stack up?)" >&2; exit 1; }

curl -sf "$idp/token" -d grant_type=authorization_code -d "code=$code" -d "client_id=$client" \
  -d "redirect_uri=$redirect" -d "code_verifier=$verifier" |
  python3 -c 'import json, sys; print(json.load(sys.stdin)["access_token"])'
