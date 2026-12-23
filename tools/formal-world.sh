#!/usr/bin/env bash
# Start the formal HTTPS/WSS development cluster:
# Auth + Game + East/West World + Housing + Gate (guest login disabled).
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
mkdir -p bin/tls

CERT="$root/bin/tls/dev.crt"
KEY="$root/bin/tls/dev.key"
if [[ ! -f "$CERT" || ! -f "$KEY" ]]; then
    openssl req -x509 -newkey rsa:2048 -nodes \
        -keyout "$KEY" -out "$CERT" -days 30 \
        -subj "/CN=127.0.0.1" \
        -addext "subjectAltName=IP:127.0.0.1,DNS:localhost" >/dev/null 2>&1
    chmod 600 "$KEY"
fi

go build -o bin/auth ./apps/auth/cmd
go build -o bin/game ./apps/game/cmd
go build -o bin/world ./apps/world/cmd
go build -o bin/housing ./apps/housing/cmd
go build -o bin/social ./apps/social/cmd
go build -o bin/match ./apps/match/cmd
go build -o bin/trade ./apps/trade/cmd
go build -o bin/gate ./apps/gate/cmd
go build -o bin/admin ./apps/admin/cmd

AUTH_PORT="${GRAIN_AUTH_PORT:-8443}"
AUTH_GATE_SOURCE="${GRAIN_AUTH_GATE_SOURCE:-etcd}"
GATE_PORT="${GRAIN_GATE_PORT:-8444}"
GATE_TCP_PORT="${GRAIN_GATE_TCP_PORT:-8445}"
GATE_KCP_PORT="${GRAIN_GATE_KCP_PORT:-8446}"
ADMIN_PORT="${GRAIN_ADMIN_PORT:-8450}"
GATE_KCP_KEY="${GRAIN_GATE_KCP_KEY:-dev-kcp-key-$(openssl rand -hex 12)}"
INTERNAL_TOKEN="${GRAIN_AUTH_INTERNAL_TOKEN:-dev-internal-token-$(openssl rand -hex 8)}"
ADMIN_TOKEN="${GRAIN_AUTH_ADMIN_TOKEN:-dev-admin-token-$(openssl rand -hex 8)}"
GM_TOKEN="${GRAIN_ADMIN_GM_TOKEN:-dev-gm-token-$(openssl rand -hex 8)}"
OPS_TOKEN="${GRAIN_ADMIN_OPS_TOKEN:-dev-ops-token-$(openssl rand -hex 8)}"

cd bin
cfg=(-c "$root/config/base.toml" -c "$root/config/dev.toml")
private=()
if [[ -f "$root/config/secret.toml" ]]; then private=(-c "$root/config/secret.toml"); fi

pids=()
cleanup() {
    for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
    wait || true
}
trap cleanup EXIT
trap 'exit 0' INT TERM

GRAIN_AUTH_ADDR="127.0.0.1:${AUTH_PORT}" \
GRAIN_AUTH_TLS_CERT="$CERT" \
GRAIN_AUTH_TLS_KEY="$KEY" \
GRAIN_AUTH_INTERNAL_TOKEN="$INTERNAL_TOKEN" \
GRAIN_AUTH_ADMIN_TOKEN="$ADMIN_TOKEN" \
GRAIN_AUTH_GATE_SOURCE="$AUTH_GATE_SOURCE" \
GRAIN_AUTH_SERVERS="${GRAIN_AUTH_SERVERS:-grain_game_dev=wss://127.0.0.1:${GATE_PORT}/ws|tls://127.0.0.1:${GATE_TCP_PORT}|kcp://127.0.0.1:${GATE_KCP_PORT}}" \
./auth "${cfg[@]}" "${private[@]}" & pids+=("$!")

./game "${cfg[@]}" "${private[@]}" & pids+=("$!")

unset GRAIN_MONGO_URI GRAIN_MONGO_USERNAME GRAIN_MONGO_PASSWORD
unset GRAIN_REDIS_ADDR GRAIN_REDIS_USERNAME GRAIN_REDIS_PASSWORD

export GRAIN_SMALL_WORLD=1
export GRAIN_STATIC_COLLISION="${GRAIN_STATIC_COLLISION:-1}"
GRAIN_REGION_SIDE=west GRAIN_PATROL_COUNT=0 ./world "${cfg[@]}" & pids+=("$!")
GRAIN_REGION_SIDE=east GRAIN_PATROL_COUNT="${GRAIN_PATROL_COUNT:-1}" ./world "${cfg[@]}" & pids+=("$!")
./housing "${cfg[@]}" & pids+=("$!")
./social "${cfg[@]}" & pids+=("$!")
./match "${cfg[@]}" & pids+=("$!")
./trade "${cfg[@]}" & pids+=("$!")

GRAIN_GATE_PORT="$GATE_PORT" \
GRAIN_GATE_TCP_PORT="$GATE_TCP_PORT" \
GRAIN_GATE_KCP_PORT="$GATE_KCP_PORT" \
GRAIN_GATE_KCP_KEY="$GATE_KCP_KEY" \
GRAIN_GATE_STATS_INTERVAL="${GRAIN_GATE_STATS_INTERVAL:-30s}" \
GRAIN_GATE_TLS_CERT="$CERT" \
GRAIN_GATE_TLS_KEY="$KEY" \
GRAIN_AUTH_URL="https://127.0.0.1:${AUTH_PORT}" \
GRAIN_AUTH_CA_CERT="$CERT" \
GRAIN_AUTH_INTERNAL_TOKEN="$INTERNAL_TOKEN" \
GRAIN_GATE_ALLOW_GUEST=false \
GRAIN_GATE_DIRECT_MOVE=true \
./gate "${cfg[@]}" & pids+=("$!")

GRAIN_ADMIN_ADDR="127.0.0.1:${ADMIN_PORT}" \
GRAIN_ADMIN_AUTH_URL="https://127.0.0.1:${AUTH_PORT}" \
GRAIN_ADMIN_AUTH_CA_CERT="$CERT" \
GRAIN_AUTH_ADMIN_TOKEN="$ADMIN_TOKEN" \
GRAIN_ADMIN_GM_TOKEN="$GM_TOKEN" \
GRAIN_ADMIN_OPS_TOKEN="$OPS_TOKEN" \
./admin "${cfg[@]}" & pids+=("$!")

for i in {1..60}; do
    for pid in "${pids[@]}"; do kill -0 "$pid" || exit 1; done
    if curl -fs --cacert "$CERT" --max-time 1 "https://127.0.0.1:${AUTH_PORT}/healthz" >/dev/null \
       && curl -fs --cacert "$CERT" --max-time 1 "https://127.0.0.1:${GATE_PORT}/readyz" >/dev/null \
       && curl -fs --max-time 1 "http://127.0.0.1:${ADMIN_PORT}/healthz" >/dev/null; then
        echo "Formal multi-transport cluster ready (Auth gate source: ${AUTH_GATE_SOURCE})."
        echo "  Auth HTTPS     : https://127.0.0.1:${AUTH_PORT}"
        echo "  GM/Ops Console : http://127.0.0.1:${ADMIN_PORT}/ (tokens via GRAIN_ADMIN_GM_TOKEN / GRAIN_ADMIN_OPS_TOKEN)"
        echo "  Gate WSS(Web)  : wss://127.0.0.1:${GATE_PORT}/ws (guest disabled)"
        echo "  Gate TCP(PC)   : tls://127.0.0.1:${GATE_TCP_PORT} (4-byte BE length + Protobuf)"
        echo "  Gate KCP(Mob)  : udp://127.0.0.1:${GATE_KCP_PORT} (KCP turbo + AES-256)"
        echo "  Robot WSS      : go run ./apps/robot -auth https://127.0.0.1:${AUTH_PORT} -auth-ca $CERT -transport ws"
        echo "  Robot TCP+TLS  : go run ./apps/robot -auth https://127.0.0.1:${AUTH_PORT} -auth-ca $CERT -transport tcp"
        echo "  Robot KCP      : GRAIN_GATE_KCP_KEY=<key> go run ./apps/robot -auth https://127.0.0.1:${AUTH_PORT} -auth-ca $CERT -transport kcp"
        echo "  Godot PC TCP   : -- --auth=https://127.0.0.1:${AUTH_PORT} --transport=tcp --insecure-tls"
        echo "  Godot Web WSS  : -- --auth=https://127.0.0.1:${AUTH_PORT} --transport=ws --insecure-tls"
        wait -n
        exit 1
    fi
    sleep 1
done
echo "Timed out waiting for formal cluster" >&2
exit 1
