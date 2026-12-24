#!/usr/bin/env bash
# Automated end-to-end verification against a running formal cluster (tools/formal-world.sh).
# Verifies:
#   1. GET /v1/servers leaks zero Gate IP/port/URLs
#   2. Robot formal login + character select + cross-region move over WSS, TCP+TLS, and KCP
#   3. Optional Admin Console API checks when GRAIN_ADMIN_API_KEY (Scoped Bearer Key) is set
set -euo pipefail
cd "$(dirname "$0")/.."

AUTH_PORT="${GRAIN_AUTH_PORT:-8443}"
ADMIN_PORT="${GRAIN_ADMIN_PORT:-8450}"
CERT="${GRAIN_AUTH_CA_CERT:-$PWD/bin/tls/dev.crt}"
AUTH_URL="https://127.0.0.1:${AUTH_PORT}"
ADMIN_URL="http://127.0.0.1:${ADMIN_PORT}"

echo "[1/5] Checking Auth /v1/servers leaks no raw Gate addresses..."
SERVERS_JSON="$(curl -fsS --cacert "$CERT" "${AUTH_URL}/v1/servers")"
echo "  /v1/servers => ${SERVERS_JSON}"
if echo "$SERVERS_JSON" | grep -Eq 'wss://|tls://|kcp://|127\.0\.0\.1|8444|8445|8446'; then
    echo "FAIL: /v1/servers leaked raw Gate endpoint!" >&2
    exit 1
fi

echo "[2/5] Robot formal login + cross-region over WSS (Web)..."
go run ./apps/robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport ws -cross-node

echo "[3/5] Robot formal login + cross-region over TCP+TLS (PC)..."
go run ./apps/robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport tcp -cross-node

if [[ -n "${GRAIN_GATE_KCP_KEY:-}" ]]; then
    echo "[4/5] Robot formal login + cross-region over KCP+AES-256 (Mobile)..."
    go run ./apps/robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport kcp -cross-node
else
    echo "[4/5] Skipping KCP check (export GRAIN_GATE_KCP_KEY matching formal-world.sh to include KCP)."
fi

echo "[5/5] Checking Admin Governance Console health..."
curl -fsS "${ADMIN_URL}/healthz"
if [[ -n "${GRAIN_ADMIN_API_KEY:-}" ]]; then
    curl -fsS -H "Authorization: Bearer ${GRAIN_ADMIN_API_KEY}" "${ADMIN_URL}/api/ops/overview" >/dev/null
    echo "  Ops overview API (Scoped API Key) OK."
fi

echo "Formal Baseline OK!"
