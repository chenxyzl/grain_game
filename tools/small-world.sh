#!/usr/bin/env bash
# Start the demo against existing etcd and configured MongoDB/Redis.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
mkdir -p bin
go build -o bin/game ./apps/game/cmd
go build -o bin/world ./apps/world/cmd
go build -o bin/gate ./apps/gate/cmd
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
./game "${cfg[@]}" "${private[@]}" & pids+=("$!")
unset GRAIN_MONGO_URI GRAIN_MONGO_USERNAME GRAIN_MONGO_PASSWORD
unset GRAIN_REDIS_ADDR GRAIN_REDIS_USERNAME GRAIN_REDIS_PASSWORD
export GRAIN_SMALL_WORLD=1
GRAIN_REGION_SIDE=west GRAIN_PATROL_COUNT=0 ./world "${cfg[@]}" & pids+=("$!")
GRAIN_REGION_SIDE=east GRAIN_PATROL_COUNT="${GRAIN_PATROL_COUNT:-1}" ./world "${cfg[@]}" & pids+=("$!")
./gate "${cfg[@]}" & pids+=("$!")
for i in {1..60}; do
    for pid in "${pids[@]}"; do kill -0 "$pid" || exit 1; done
    if curl -fs --max-time 1 "http://127.0.0.1:${GRAIN_GATE_PORT:-8080}/readyz" >/dev/null; then
        echo "Ready. Open client/project.godot and press F5. Ctrl+C stops the demo."
        wait -n
        exit 1
    fi
    sleep 1
done
echo "Timed out waiting for the world" >&2
exit 1
