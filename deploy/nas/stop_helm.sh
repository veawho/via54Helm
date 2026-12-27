#!/usr/bin/env bash
set -euo pipefail
LOGS="/volume1/homes/veawho/via54-helm-suite/logs"
for f in "$LOGS"/*.pid; do
  [ -f "$f" ] || continue
  pid=$(cat "$f" 2>/dev/null || true)
  if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
    kill "$pid" 2>/dev/null || true
    echo "[STOPPED] $(basename "$f" .pid) (pid=$pid)"
  fi
  rm -f "$f"
done
