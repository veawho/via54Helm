#!/usr/bin/env bash
set -euo pipefail

SUITE="/volume1/homes/veawho/via54-helm-suite"
HELM="$SUITE/via54Helm"
DATA="$SUITE/data"
LOGS="$SUITE/logs"
PY="/volume1/homes/veawho/py313-venv/bin/python"
SOCIALROI_RO="/volume1/homes/veawho/via54-socialroi-pro-ro"

# via54Lab NAS Ecosystem Auto-Wiring
export VIA54_HUB_URL="http://127.0.0.1:8100"
export VIA54_MCG_URL="http://127.0.0.1:8107"
export VIA54_KB_URL="${VIA54_KB_URL:-http://127.0.0.1:8547}"
export VIA54_MINDNOTE_URL="${VIA54_MINDNOTE_URL:-http://127.0.0.1:8546}"
export VIA54_NTFY_URL="${VIA54_NTFY_URL:-http://127.0.0.1:8580}"
export VIA54_NTFY_TOPIC="${VIA54_NTFY_TOPIC:-via54-omnihub}"
export VIA54_PV_NTFY_TOPIC="${VIA54_PV_NTFY_TOPIC:-via54-omnihub-pv}"
export VIA54_NTFY_AUTO_PUSH="${VIA54_NTFY_AUTO_PUSH:-1}"
export VIA54_SEARXNG_URL="${VIA54_SEARXNG_URL:-http://127.0.0.1:8080}"
export VIA54_LLM_BASE_URL="${VIA54_LLM_BASE_URL:-http://127.0.0.1:8561/v1}"

[ -f "/volume1/homes/veawho/.via54_env" ] && source "/volume1/homes/veawho/.via54_env" || true

mkdir -p "$DATA/hub" "$LOGS"

start_if_down() {
  local name="$1"; local port="$2"; shift 2
  if curl --noproxy '*' -fsS --max-time 2 "http://127.0.0.1:${port}/health" >/dev/null 2>&1; then
    return 0
  fi
  nohup "$@" >> "$LOGS/${name}.log" 2>&1 < /dev/null &
  echo $! > "$LOGS/${name}.pid"
  for _ in $(seq 1 30); do
    if curl --noproxy '*' -fsS --max-time 1 "http://127.0.0.1:${port}/health" >/dev/null 2>&1; then
      echo "[UP] ${name} :${port}"
      return 0
    fi
    sleep 0.3
  done
  echo "[WARN] ${name} :${port} did not respond in time"
}

start_if_down "helm-core"           8100 "$HELM/bin/via54-helm-linux-amd64" -host 0.0.0.0 -port 8100 -data-dir "$DATA/hub"
start_if_down "helm-studio"         8101 "$PY" "$SUITE/via54HelmStudio/composer/server.py" --host 127.0.0.1 --port 8101 --db "$DATA/composer.db" --hub-url http://127.0.0.1:8100
start_if_down "helm-dispatch"       8102 "$PY" "$SUITE/via54HelmStudio/dispatch/server.py" --host 127.0.0.1 --port 8102 --db "$DATA/dispatch.db" --hub-url http://127.0.0.1:8100
start_if_down "helm-leads"          8105 "$PY" "$SUITE/via54HelmPulse/leads/server.py"     --host 127.0.0.1 --port 8105 --db "$DATA/leads.db"    --hub-url http://127.0.0.1:8100
start_if_down "helm-pulse"          8103 "$PY" "$SUITE/via54HelmPulse/pulse/server.py"     --host 127.0.0.1 --port 8103 --db "$DATA/pulse.db"    --hub-url http://127.0.0.1:8100 --leads-url http://127.0.0.1:8105
start_if_down "helm-geo"            8104 "$PY" "$SUITE/via54HelmGEO/server.py"             --host 127.0.0.1 --port 8104 --db "$DATA/geo_lab.db"  --hub-url http://127.0.0.1:8100
start_if_down "helm-socialroi-pro"  8106 "$PY" "$HELM/bridges/socialroi-pro/server.py"     --host 127.0.0.1 --port 8106 --socialroi-dir "$SOCIALROI_RO" --hub-url http://127.0.0.1:8100
start_if_down "via54-mcg"           8107 "$PY" "$SUITE/via54MCG/server.py"                 --host 127.0.0.1 --port 8107 --db "$DATA/mcg_engine.db" --hub-url http://127.0.0.1:8100

for p in 8101 8102 8103 8104 8105 8106 8107; do
  curl --noproxy '*' -fsS -X POST "http://127.0.0.1:8100/api/v1/modules/register" \
    -H "Content-Type: application/json" \
    -d '{"base_url":"http://127.0.0.1:'"${p}"'"}' >/dev/null || true
done
echo "[READY] via54Helm 5-Repo Suite online on :8100"
