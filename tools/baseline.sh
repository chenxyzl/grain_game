#!/usr/bin/env bash
# Run against an empty small world. The guest writes a daily check-in.
set -euo pipefail
cd "$(dirname "$0")/.."
url="ws://127.0.0.1:${GRAIN_GATE_PORT:-8080}/ws"
godot=${GODOT_BIN:-/mnt/d/apps/Godot/godot_console.exe}
project=$PWD/client
if [[ $godot == *.exe ]]; then project=$(wslpath -w "$project"); fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
unset GRAIN_ROBOT_KEY
go build -o "$work/robot" ./apps/robot
"$work/robot" -url "$url" -cross-node
"$work/robot" -url "$url"
peer() {
    timeout 45 "$godot" --headless --path "$project" -- --peers "--url=$url" >"$work/$1" 2>&1 &&
        grep -F 'PEER OK' "$work/$1"
}
peer one & a=$!
peer two & b=$!
result=0
wait "$a" || result=1
wait "$b" || result=1
if ((result)); then echo 'Two-client AOI verification failed' >&2; exit 1; fi
echo 'Baseline OK'
