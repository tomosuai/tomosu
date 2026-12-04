#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

# Runs the demo end to end without Docker and checks that every planted
# problem is found and linked to its code with production evidence.
#
#   bench/evals/demo-e2e.sh            # about 6 minutes
#
# Needs python3 (the demo's packages are installed into a virtualenv under
# .cache/evals/demo-venv) and a built bin/tomosu. Everything listens on
# 127.0.0.1 and is stopped at the end.
set -euo pipefail
# A test run never sends anything to the cloud (the Makefile sets the same).
export DO_NOT_TRACK=1
export TOMOSU_SIGNALS_ON_EXIT=0
root="$(cd "$(dirname "$0")/../.." && pwd)"
bin="$root/bin/tomosu"
cache="$root/.cache/evals"
data="$(mktemp -d)"
venv="$cache/demo-venv"
minutes="${DEMO_MINUTES:-5}"
token=demo-e2e-check-token
pids=()
cleanup() {
  rc=$?
  if [ "$rc" -ne 0 ]; then
    for f in engine partners shop loadgen; do
      [ -s "$data/$f.log" ] && { echo "--- last lines of $f.log"; tail -15 "$data/$f.log"; }
    done
  fi
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
  rm -rf "$data"
}
trap cleanup EXIT

[ -x "$bin" ] || { echo "build first: make build"; exit 1; }
# (Re)install when the demo's requirements change.
req_sum="$(sha256sum "$root/demo/requirements.txt" | cut -d' ' -f1)"
if [ ! -x "$venv/bin/opentelemetry-instrument" ] || [ "$(cat "$venv/.requirements" 2>/dev/null)" != "$req_sum" ]; then
  [ -x "$venv/bin/pip" ] || python3 -m venv "$venv"
  "$venv/bin/pip" install -q -r "$root/demo/requirements.txt"
  echo "$req_sum" >"$venv/.requirements"
fi

mkdir -p "$data/indexes"
"$bin" index "$root/demo/shop" --repo demo/shop --commit demo-1 --service shop --version demo-1 --out "$data/indexes/shop.json" >/dev/null
"$bin" index "$root/demo/partners" --repo demo/partners --commit demo-1 --service partners --version demo-1 --out "$data/indexes/partners.json" >/dev/null

(cd "$data" && TOMOSU_UI_TOKEN=$token TOMOSU_LLM_ENABLED=false exec "$bin" run --ui 127.0.0.1:7600 --data-dir "$data" \
  --index-dir "$data/indexes" --eval-interval 30s \
  --source demo/shop="$root/demo/shop" --source demo/partners="$root/demo/partners") >"$data/engine.log" 2>&1 &
pids+=($!)
for _ in $(seq 30); do
  curl -s --noproxy '*' -o /dev/null http://127.0.0.1:7600/ && break
  sleep 1
done
curl -s --noproxy '*' -o /dev/null http://127.0.0.1:7600/ || { echo "engine did not start (is port 7600, 4317 or 4318 in use?)"; exit 1; }

export OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf \
  OTEL_TRACES_EXPORTER=otlp OTEL_METRICS_EXPORTER=otlp OTEL_LOGS_EXPORTER=otlp OTEL_METRIC_EXPORT_INTERVAL=10000 \
  OTEL_PYTHON_LOGGING_AUTO_INSTRUMENTATION_ENABLED=true OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=false \
  NO_PROXY=127.0.0.1,localhost no_proxy=127.0.0.1,localhost
(cd "$root/demo/partners" && OTEL_SERVICE_NAME=partners OTEL_RESOURCE_ATTRIBUTES=service.version=demo-1,deployment.environment.name=demo \
  exec "$venv/bin/opentelemetry-instrument" "$venv/bin/uvicorn" app:app --host 127.0.0.1 --port 8001) >"$data/partners.log" 2>&1 &
pids+=($!)
sleep 3
(cd "$root/demo/shop" && OTEL_SERVICE_NAME=shop OTEL_RESOURCE_ATTRIBUTES=service.version=demo-1,deployment.environment.name=demo \
  PAYMENTS_URL=http://127.0.0.1:8001 PRICING_URL=http://127.0.0.1:8001 NOTIFICATIONS_URL=http://127.0.0.1:8001 AI_PROVIDER_URL=http://127.0.0.1:8001 \
  exec "$venv/bin/opentelemetry-instrument" "$venv/bin/uvicorn" app:app --host 127.0.0.1 --port 8000) >"$data/shop.log" 2>&1 &
pids+=($!)
sleep 5
(SHOP_URL=http://127.0.0.1:8000 exec "$venv/bin/python" -u "$root/demo/loadgen/loadgen.py") >"$data/loadgen.log" 2>&1 &
pids+=($!)

echo "demo running; sending traffic for $minutes minutes"
sleep $((minutes * 60))
kill -0 "${pids[0]}" 2>/dev/null || { echo "engine stopped while the demo ran"; exit 1; }

curl -s --noproxy '*' -H "Authorization: Bearer $token" 'http://127.0.0.1:7600/api/findings?view=all' >"$data/findings.json"
curl -s --noproxy '*' -H "Authorization: Bearer $token" http://127.0.0.1:7600/api/runtime/status >"$data/status.json"
# DEMO_KEEP=<folder> keeps the findings for a look afterwards.
[ -n "${DEMO_KEEP:-}" ] && mkdir -p "$DEMO_KEEP" && cp "$data/findings.json" "$data/status.json" "$data/engine.log" "$DEMO_KEEP/"
python3 - "$data" "$root/bench/evals/demo-expected.yaml" <<'PY'
import json, sys, yaml
data, expected = sys.argv[1], sys.argv[2]
d = json.load(open(f"{data}/findings.json"))
st = json.load(open(f"{data}/status.json"))
got = set()
for f in d.get("findings", []):
    f = f.get("finding", f)
    got.add((f.get("check_id"), f.get("origin"), f.get("location", {}).get("symbol", "")))
exp = yaml.safe_load(open(expected))["expected"]
missing = [e for e in exp if (e["check"], e["origin"], e["function"]) not in got]
print(f"received {st['items_received']} items, dropped {st['items_dropped']}, {len(got)} findings")
for e in exp:
    mark = "ok  " if e not in missing else "MISS"
    print(f"{mark} {e['origin']:18} {e['check']:42} {e['function']}  ({e['planted']})")
if st["items_dropped"]:
    print("FAIL: the engine dropped telemetry")
    sys.exit(1)
if missing:
    print(f"FAIL: {len(missing)} planted problem(s) not found as expected")
    sys.exit(1)
print("demo end to end: every planted problem found and linked to its code")
PY
