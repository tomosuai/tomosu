#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Waits until the running LiteLLM demo (demo/docker-compose.litellm.yml) shows
# what docs/try-it/20-litellm.md promises, then prints a summary. Exits
# non-zero if that doesn't happen within the time limit. Used by CI.
set -euo pipefail
UI="${UI:-http://127.0.0.1:7600}"
LIMIT="${LIMIT:-480}"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

# 1. Traces from both the support bot and the LiteLLM Proxy reach the engine.
echo "waiting for traces from the support bot and the LiteLLM Proxy (up to ${LIMIT}s)..."
start=$(date +%s)
while true; do
  if curl -fsS "$UI/api/runtime/services" -o "$tmp/services.json" 2>/dev/null && python3 - "$tmp/services.json" <<'PY'
import json, sys
svcs = {s["name"]: s for s in json.load(open(sys.argv[1]))["services"]}
bot, proxy = svcs.get("support-bot"), svcs.get("litellm-proxy")
sys.exit(0 if bot and proxy and bot["requests"] >= 30 and bot["linked_endpoints"] >= 2 else 1)
PY
  then break; fi
  if (( $(date +%s) - start > LIMIT )); then
    echo "FAILED: no traces from both services after ${LIMIT}s"; curl -sS "$UI/api/runtime/status" || true; exit 1
  fi
  sleep 10
done
python3 - "$tmp/services.json" <<'PY'
import json, sys
for s in json.load(open(sys.argv[1]))["services"]:
    print(f'{s["name"]:>14}: {s["requests"]} requests, {s["linked_endpoints"]} of {s["endpoints"]} endpoints linked to code')
PY

# 2. The planted retry loop is found in the code and confirmed by production:
# Pre-merge + Runtime on summarize_ticket. The correct path (classify_ticket)
# has no code finding.
echo "waiting for the Pre-merge + Runtime finding on summarize_ticket (up to ${LIMIT}s)..."
start=$(date +%s)
while true; do
  curl -fsS "$UI/api/findings" -o "$tmp/findings.json" 2>/dev/null || echo '{"findings":[]}' >"$tmp/findings.json"
  if python3 - "$tmp/findings.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
fs = d if isinstance(d, list) else d.get("findings") or []
want = [f for f in fs if f.get("origin") == "pre-merge+runtime"
        and f.get("check_id") == "E18.openai-429-rate.pre-merge"
        and (f.get("location") or {}).get("symbol") == "summarize_ticket"]
wrong = [f for f in fs if f.get("origin", "").startswith("pre-merge")
         and (f.get("location") or {}).get("symbol") == "classify_ticket"]
if wrong:
    print("FAILED: a code finding on the correct path:", [f["check_id"] for f in wrong]); sys.exit(2)
sys.exit(0 if want else 1)
PY
  then break; else rc=$?; [ "$rc" = 2 ] && exit 1; fi
  if (( $(date +%s) - start > LIMIT )); then
    echo "FAILED: no Pre-merge + Runtime finding on summarize_ticket after ${LIMIT}s"; exit 1
  fi
  sleep 10
done
python3 - "$tmp/findings.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
fs = d if isinstance(d, list) else d.get("findings") or []
for f in fs:
    if f.get("origin") == "pre-merge+runtime":
        l = f.get("location") or {}
        print(f'  Pre-merge + Runtime: {f["check_id"]} in {l.get("file")}:{l.get("start_line")} {l.get("symbol")}')
PY
echo "OK: the LiteLLM demo works as the guide describes"
