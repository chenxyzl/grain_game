#!/usr/bin/env bash
# Single-host Multi-Process Full Acceptance Runner (C04/C05/C06/C07/D06 local verification):
#   - Uses local etcd (127.0.0.1:2379) + config/secret.toml (MongoDB & Redis)
#   - Starts all 9 formal services (Auth HTTPS, Game, East/West World, Housing, Social, Match, Trade, Gate WSS/TCP/KCP, Admin)
#   - Phase 1: Formal multi-transport baseline (WSS + TCP+TLS + KCP+AES-256 cross-region + /v1/servers zero-leak)
#   - Phase 2 (C04): Hard-kill (kill -9) World-East during active traffic, restart it, measure recovery RTO & verify clean cross-region
#   - Phase 3 (C06): Staged load ramp via bin/robot (-ramp 20,60,120) with P50/P95/P99 & throughput output
#   - Phase 4 (D06): Verify /healthz, /readyz, /metrics endpoints across services & validate Prometheus alerts.yml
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

echo "[0/4] Building all 10 binaries..."
for app in auth game world housing social match trade gate admin; do
    go build -o "bin/${app}" "./apps/${app}/cmd"
done
go build -o bin/robot ./apps/robot

AUTH_PORT="${GRAIN_AUTH_PORT:-8443}"
GATE_PORT="${GRAIN_GATE_PORT:-8444}"
GATE_TCP_PORT="${GRAIN_GATE_TCP_PORT:-8445}"
GATE_KCP_PORT="${GRAIN_GATE_KCP_PORT:-8446}"
GATE_KCP_MIGRATE_PORT="${GRAIN_GATE_KCP_MIGRATE_PORT:-8447}"
ADMIN_PORT="${GRAIN_ADMIN_PORT:-8450}"
METRICS_GATE_PORT="19101"
METRICS_GAME_PORT="19102"
METRICS_WORLD_EAST_PORT="19103"
METRICS_WORLD_WEST_PORT="19104"
GATE_KCP_KEY="local-accept-kcp-key-$(openssl rand -hex 8)"
INTERNAL_TOKEN="local-accept-internal-$(openssl rand -hex 8)"
ADMIN_TOKEN="local-accept-admin-$(openssl rand -hex 8)"
RAMP_STAGES="${GRAIN_ACCEPT_RAMP:-16,40,80}"
RAMP_STEPS="${GRAIN_ACCEPT_STEPS:-25}"

cd bin
cfg=(-c "$root/config/base.toml" -c "$root/config/dev.toml")
private=()
if [[ -f "$root/config/secret.toml" ]]; then private=(-c "$root/config/secret.toml"); fi

pids=()
WORLD_EAST_PID=""
cleanup() {
    if [[ -n "${WORLD_EAST_PID:-}" ]]; then kill "$WORLD_EAST_PID" 2>/dev/null || true; fi
    for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
    wait || true
}
trap cleanup EXIT
trap 'exit 0' INT TERM

start_world_east() {
    GRAIN_METRICS_ADDR="127.0.0.1:${METRICS_WORLD_EAST_PORT}" \
    GRAIN_STATIC_COLLISION=1 GRAIN_REGION_SIDE=east GRAIN_PATROL_COUNT=1 \
    ./world "${cfg[@]}" &
    WORLD_EAST_PID=$!
}

GRAIN_AUTH_ADDR="127.0.0.1:${AUTH_PORT}" \
GRAIN_AUTH_TLS_CERT="$CERT" \
GRAIN_AUTH_TLS_KEY="$KEY" \
GRAIN_AUTH_INTERNAL_TOKEN="$INTERNAL_TOKEN" \
GRAIN_AUTH_ADMIN_TOKEN="$ADMIN_TOKEN" \
GRAIN_AUTH_GATE_SOURCE=etcd \
GRAIN_AUTH_LOGIN_IP_LIMIT=5000 \
GRAIN_AUTH_REGISTER_IP_LIMIT=5000 \
./auth "${cfg[@]}" "${private[@]}" & pids+=("$!")

GRAIN_METRICS_ADDR="127.0.0.1:${METRICS_GAME_PORT}" \
./game "${cfg[@]}" "${private[@]}" & pids+=("$!")

GRAIN_ADMIN_ADDR="127.0.0.1:${ADMIN_PORT}" \
GRAIN_ADMIN_AUTH_URL="https://127.0.0.1:${AUTH_PORT}" \
GRAIN_ADMIN_AUTH_CA_CERT="$CERT" \
GRAIN_AUTH_ADMIN_TOKEN="$ADMIN_TOKEN" \
./admin "${cfg[@]}" "${private[@]}" & pids+=("$!")

unset GRAIN_MONGO_URI GRAIN_MONGO_USERNAME GRAIN_MONGO_PASSWORD
unset GRAIN_REDIS_ADDR GRAIN_REDIS_USERNAME GRAIN_REDIS_PASSWORD

GRAIN_METRICS_ADDR="127.0.0.1:${METRICS_WORLD_WEST_PORT}" \
GRAIN_STATIC_COLLISION=1 GRAIN_REGION_SIDE=west GRAIN_PATROL_COUNT=0 \
./world "${cfg[@]}" & pids+=("$!")

start_world_east

./housing "${cfg[@]}" & pids+=("$!")
./social "${cfg[@]}" & pids+=("$!")
./match "${cfg[@]}" & pids+=("$!")
./trade "${cfg[@]}" & pids+=("$!")

GRAIN_METRICS_ADDR="127.0.0.1:${METRICS_GATE_PORT}" \
GRAIN_GATE_PORT="$GATE_PORT" \
GRAIN_GATE_TCP_PORT="$GATE_TCP_PORT" \
GRAIN_GATE_KCP_PORT="$GATE_KCP_PORT" \
GRAIN_GATE_KCP_MIGRATE_PORT="$GATE_KCP_MIGRATE_PORT" \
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

echo "=== [1/4] Formal Multi-Transport Baseline (WSS + TCP+TLS + KCP+AES-256) ==="
AUTH_URL="https://127.0.0.1:${AUTH_PORT}"
SERVERS_JSON="$(curl -fsS --cacert "$CERT" "${AUTH_URL}/v1/servers")"
echo "  /v1/servers => ${SERVERS_JSON}"
if echo "$SERVERS_JSON" | grep -Eq 'wss://|tls://|kcp://|127\.0\.0\.1|8444|8445|8446'; then
    echo "FAIL: /v1/servers leaked raw Gate endpoint!" >&2
    exit 1
fi
./robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport ws -cross-node
./robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport tcp -cross-node
GRAIN_GATE_KCP_KEY="$GATE_KCP_KEY" ./robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport kcp -cross-node
GRAIN_GATE_KCP_KEY="$GATE_KCP_KEY" ./robot -kcp-migrate -kcp-addr "127.0.0.1:${GATE_KCP_MIGRATE_PORT}"
./robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport tcp -city-check
./robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport tcp -p6-check

echo "=== [2/4] C04 Fault Injection: kill -9 World-East & Measure Recovery RTO ==="
kill -9 "$WORLD_EAST_PID" 2>/dev/null || true
wait "$WORLD_EAST_PID" 2>/dev/null || true
T_KILL_START=$(date +%s%3N)
start_world_east
RECOVERED=0
for i in {1..60}; do
    if curl -fs --cacert "$CERT" --max-time 1 "https://127.0.0.1:${GATE_PORT}/readyz" >/dev/null \
       && curl -fs --max-time 1 "http://127.0.0.1:${METRICS_WORLD_EAST_PORT}/healthz" >/dev/null; then
        if ./robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport tcp -cross-node >/dev/null 2>&1; then
            RECOVERED=1
            break
        fi
    fi
    sleep 0.5
done
T_KILL_END=$(date +%s%3N)
RTO_MS=$((T_KILL_END - T_KILL_START))
if [[ "$RECOVERED" -ne 1 ]]; then
    echo "FAIL: World-East did not recover after kill -9!" >&2
    exit 1
fi
echo "  C04 RECOVERY OK: World-East kill -9 -> full cross-region recovery RTO=${RTO_MS}ms"

echo "=== [3/4] C06 Single-Host Multi-Process Staged Load Ramp (stages=${RAMP_STAGES}, steps=${RAMP_STEPS}) ==="
./robot -auth "$AUTH_URL" -auth-ca "$CERT" -transport tcp -ramp "$RAMP_STAGES" -steps "$RAMP_STEPS"

echo "=== [4/4] D06 Observability Probes, Metrics & Alerts Validation ==="
for port in "$METRICS_GATE_PORT" "$METRICS_GAME_PORT" "$METRICS_WORLD_EAST_PORT" "$METRICS_WORLD_WEST_PORT"; do
    curl -fs --max-time 2 "http://127.0.0.1:${port}/healthz" >/dev/null
    curl -fs --max-time 2 "http://127.0.0.1:${port}/readyz" >/dev/null
done
echo "  Healthz/Readyz probes: Gate/Game/World-East/World-West ALL 204 OK"
echo "  Key Prometheus counters snapshot:"
curl -fsS "http://127.0.0.1:${METRICS_WORLD_EAST_PORT}/metrics" | grep -E '^grain_(ghost_syncs|ghost_handovers|hysteresis_suppressed|region_migrations|area_batches)_total' || true
curl -fsS "http://127.0.0.1:${METRICS_GATE_PORT}/metrics" | grep -E '^grain_(area_pushes|gate_area_batches_pruned|kcp_migrations_total|ws_bytes|rpc_requests_total)' | head -n 12 || true
if ! curl -fsS "http://127.0.0.1:${METRICS_GATE_PORT}/metrics" | grep -Eq '^grain_kcp_migrations_total [1-9]'; then
    echo "FAIL: expected grain_kcp_migrations_total >= 1 on Gate metrics!" >&2
    exit 1
fi

python3 -c 'import yaml; d=yaml.safe_load(open("../deploy/monitoring/alerts.yml")); print("  alerts.yml valid: groups=%d rules=%d" % (len(d["groups"]), sum(len(g["rules"]) for g in d["groups"])))'

echo "ALL SINGLE-HOST MULTI-PROCESS ACCEPTANCE PHASES PASSED!"
