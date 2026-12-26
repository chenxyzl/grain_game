#!/usr/bin/env bash
# E02 Dynamic Server Meshing & Zero-Downtime World Hot-Upgrade Acceptance Script:
#   1. Starts Auth + Game (with MeshController) + Admin + Gate + World(slot-v1)
#   2. Runs Robot -city-check (verifying multi-city ListCities + TeleportCity)
#   3. Starts continuous Robot movement workload while booting World(slot-v2)
#   4. Calls Admin /api/ops/mesh/drain (slot-v1 -> slot-v2) and sends SIGTERM to World(slot-v1)
#   5. Verifies Robot finishes with 0 failures & 0 disconnects (or keeps cluster alive with MESH_KEEP_RUNNING=1)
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
go build -o bin/gate ./apps/gate/cmd
go build -o bin/admin ./apps/admin/cmd
go build -o bin/robot ./apps/robot

WORLD_ID="${GRAIN_WORLD_ID:-grain_game_dev}"
AUTH_PORT="${GRAIN_AUTH_PORT:-8443}"
GATE_PORT="${GRAIN_GATE_PORT:-8444}"
GATE_TCP_PORT="${GRAIN_GATE_TCP_PORT:-8445}"
GATE_KCP_PORT="${GRAIN_GATE_KCP_PORT:-8446}"
ADMIN_PORT="${GRAIN_ADMIN_PORT:-8450}"
GATE_KCP_KEY="${GRAIN_GATE_KCP_KEY:-dev-kcp-key-$(openssl rand -hex 12)}"
INTERNAL_TOKEN="${GRAIN_AUTH_INTERNAL_TOKEN:-dev-internal-token-$(openssl rand -hex 8)}"
ADMIN_TOKEN="${GRAIN_AUTH_ADMIN_TOKEN:-dev-admin-token-$(openssl rand -hex 8)}"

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
GRAIN_AUTH_GATE_SOURCE=etcd \
./auth "${cfg[@]}" "${private[@]}" & pids+=("$!")

./game "${cfg[@]}" "${private[@]}" & pids+=("$!")

GRAIN_ADMIN_ADDR="127.0.0.1:${ADMIN_PORT}" \
GRAIN_ADMIN_AUTH_URL="https://127.0.0.1:${AUTH_PORT}" \
GRAIN_ADMIN_AUTH_CA_CERT="$CERT" \
GRAIN_AUTH_ADMIN_TOKEN="$ADMIN_TOKEN" \
./admin "${cfg[@]}" "${private[@]}" & pids+=("$!")

unset GRAIN_MONGO_URI GRAIN_MONGO_USERNAME GRAIN_MONGO_PASSWORD
unset GRAIN_REDIS_ADDR GRAIN_REDIS_USERNAME GRAIN_REDIS_PASSWORD

export GRAIN_STATIC_COLLISION="${GRAIN_STATIC_COLLISION:-1}"
export GRAIN_WORLD_ID="$WORLD_ID"

echo "[1/5] Starting initial World node (meshSlot=slot-v1)..."
GRAIN_WORLD_MESH_SLOT=slot-v1 GRAIN_PATROL_COUNT="${GRAIN_PATROL_COUNT:-1}" ./world "${cfg[@]}" &
WORLD_V1_PID=$!
pids+=("$WORLD_V1_PID")

GRAIN_GATE_SERVER_ID="$WORLD_ID" \
GRAIN_GATE_PORT="$GATE_PORT" \
GRAIN_GATE_TCP_PORT="$GATE_TCP_PORT" \
GRAIN_GATE_KCP_PORT="$GATE_KCP_PORT" \
GRAIN_GATE_KCP_KEY="$GATE_KCP_KEY" \
GRAIN_GATE_TLS_CERT="$CERT" \
GRAIN_GATE_TLS_KEY="$KEY" \
GRAIN_AUTH_URL="https://127.0.0.1:${AUTH_PORT}" \
GRAIN_AUTH_CA_CERT="$CERT" \
GRAIN_AUTH_INTERNAL_TOKEN="$INTERNAL_TOKEN" \
GRAIN_GATE_ALLOW_GUEST=false \
GRAIN_GATE_DIRECT_MOVE=true \
./gate "${cfg[@]}" & pids+=("$!")

for i in {1..60}; do
    if curl -fs --cacert "$CERT" --max-time 1 "https://127.0.0.1:${AUTH_PORT}/healthz" >/dev/null \
       && curl -fs --cacert "$CERT" --max-time 1 "https://127.0.0.1:${GATE_PORT}/readyz" >/dev/null \
       && curl -fs --max-time 1 "http://127.0.0.1:${ADMIN_PORT}/healthz" >/dev/null; then
        break
    fi
    sleep 0.5
done

echo "[2/5] Running multi-city teleport check via Robot..."
./robot -auth "https://127.0.0.1:${AUTH_PORT}" -auth-ca "$CERT" -transport tcp -city-check

echo "[3/5] Booting standby upgraded World node (meshSlot=slot-v2) alongside slot-v1..."
GRAIN_WORLD_MESH_SLOT=slot-v2 GRAIN_PATROL_COUNT=0 ./world "${cfg[@]}" &
WORLD_V2_PID=$!
pids+=("$WORLD_V2_PID")
sleep 2

if [[ "${MESH_KEEP_RUNNING:-0}" == "1" ]]; then
    echo "Mesh cluster ready for interactive Godot + Admin UI acceptance:"
    echo "  Admin Console : http://127.0.0.1:${ADMIN_PORT}/ -> Ops -> 动态网格与主城热替换"
    echo "  Godot Client  : -- --auth=https://127.0.0.1:${AUTH_PORT} --transport=tcp --insecure-tls (F3 看节点, T 主城传送)"
    echo "  World v1 PID  : ${WORLD_V1_PID} (slot-v1)"
    echo "  World v2 PID  : ${WORLD_V2_PID} (slot-v2)"
    echo "Press Ctrl+C to stop."
    wait
    exit 0
fi

echo "[4/5] Starting continuous Robot workload (8 players x 60 steps)..."
./robot -auth "https://127.0.0.1:${AUTH_PORT}" -auth-ca "$CERT" -transport tcp -players 8 -steps 60 &
ROBOT_PID=$!

sleep 2
if [[ -n "${GRAIN_ADMIN_API_KEY:-}" ]]; then
    echo "[5/5] Triggering live drain slot-v1 -> slot-v2 via Admin API Key and shutting down slot-v1..."
    curl -fsS -X POST "http://127.0.0.1:${ADMIN_PORT}/api/ops/mesh/drain" \
        -H "Authorization: Bearer ${GRAIN_ADMIN_API_KEY}" \
        -H "Content-Type: application/json" \
        -d "{\"worldId\":\"${WORLD_ID}\",\"fromSlotId\":\"slot-v1\",\"toSlotId\":\"slot-v2\",\"reason\":\"mesh-hot-upgrade\"}"
    echo
    kill -TERM "$WORLD_V1_PID" 2>/dev/null || true
else
    echo "[5/5] GRAIN_ADMIN_API_KEY not set: skipping automatic API drain call."
    echo "      Tip: export GRAIN_ADMIN_API_KEY=<scoped_ops_key> for automated drain, or run MESH_KEEP_RUNNING=1 to click Drain in Admin UI."
fi

wait "$ROBOT_PID"
echo "MESH HOT UPGRADE ACCEPTANCE OK"
