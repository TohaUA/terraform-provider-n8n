#!/usr/bin/env bash
# Creates the owner and an API key on a fresh, throwaway n8n and prints the
# environment for the acceptance tests. The public API cannot create its own
# first key, so this uses n8n's private API. Never point it at a real instance.
set -euo pipefail

base_url="${1:-http://127.0.0.1:5679}"
case "$base_url" in
http://127.0.0.1:* | http://localhost:*) ;;
*)
  echo "refusing to bootstrap a non-local n8n: $base_url" >&2
  exit 1
  ;;
esac

email="owner@example.com"
password="Tfacc-local-only-1"
jar="$(mktemp)"
trap 'rm -f "$jar"' EXIT

post() {
  curl -sS --fail-with-body -b "$jar" -c "$jar" -H 'Content-Type: application/json' \
    -H 'browser-id: tfacc' -X POST "$base_url/rest$1" -d "$2"
}

for _ in $(seq 60); do
  curl -sf -m 2 "$base_url/healthz/readiness" >/dev/null && break
  sleep 1
done

if ! post /owner/setup "{\"email\":\"$email\",\"firstName\":\"TF\",\"lastName\":\"Acc\",\"password\":\"$password\"}" >/dev/null 2>&1; then
  post /login "{\"emailOrLdapLoginId\":\"$email\",\"password\":\"$password\"}" >/dev/null
fi

scopes="$(curl -sS --fail-with-body -b "$jar" -H 'browser-id: tfacc' "$base_url/rest/api-keys/scopes" | jq -c '.data')"
key="$(post /api-keys "{\"label\":\"tfacc-$(date +%s)-$RANDOM\",\"expiresAt\":null,\"scopes\":$scopes}" | jq -er '.data.rawApiKey')"

echo "export N8N_BASE_URL=$base_url"
echo "export N8N_API_KEY=$key"
