#!/usr/bin/env bash
# Mide ms desde exec hasta /healthz=200 y RSS en reposo. Usa un home temporal
# y un puerto aleatorio en 127.0.0.1; mata el proceso por PID al terminar.
set -euo pipefail
cd "$(dirname "$0")/.."
BIN=${BIN:-bin/amnesia}
[ -x "$BIN" ] || make build >/dev/null
HOME_T=$(mktemp -d)
PUERTO=$((20000 + RANDOM % 20000))
printf 'escuchar: "127.0.0.1:%s"\n' "$PUERTO" > "$HOME_T/config.yaml"
PID=
trap '[ -n "$PID" ] && kill "$PID" 2>/dev/null || true; rm -rf "$HOME_T"' EXIT
t0=$(date +%s%N)
"$BIN" --home "$HOME_T" serve >/dev/null 2>&1 &
PID=$!
until curl -fs -o /dev/null "http://127.0.0.1:$PUERTO/healthz"; do
  kill -0 "$PID" 2>/dev/null || { echo "el daemon murió" >&2; exit 1; }
  sleep 0.005
done
t1=$(date +%s%N)
sleep 1
rss=$(awk '/VmRSS/ {print $2}' "/proc/$PID/status")
echo "arranque_ms=$(( (t1 - t0) / 1000000 )) rss_mb=$(awk -v k="$rss" 'BEGIN{printf "%.1f", k/1024}')"
