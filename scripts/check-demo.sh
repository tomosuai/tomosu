#!/usr/bin/env bash
# Waits until the running demo shows live traffic linked to code, then prints
# a summary. Exits non-zero if that doesn't happen within the time limit.
# Used by CI and by docs/try-it (optional check).
set -euo pipefail
UI="${UI:-http://127.0.0.1:7600}"
LIMIT="${LIMIT:-420}"
start=$(date +%s)
echo "waiting for the engine at $UI to link live traffic to code (up to ${LIMIT}s)..."
while true; do
  if out=$(curl -fsS "$UI/api/runtime/services" 2>/dev/null) && python3 - "$out" <<'PY'
import json, sys
svcs = {s["name"]: s for s in json.loads(sys.argv[1])["services"]}
shop, partners = svcs.get("shop"), svcs.get("partners")
ok = shop and partners and shop["requests"] >= 50 and shop["linked_endpoints"] >= 6 and partners["linked_endpoints"] >= 3
sys.exit(0 if ok else 1)
PY
  then break; fi
  if (( $(date +%s) - start > LIMIT )); then
    echo "FAILED: no linked traffic after ${LIMIT}s"; curl -sS "$UI/api/runtime/status" || true; exit 1
  fi
  sleep 10
done
python3 - "$(curl -fsS "$UI/api/runtime/services")" <<'PY'
import json, sys
for s in json.loads(sys.argv[1])["services"]:
    print(f'{s["name"]:>9}: {s["requests"]} requests, {s["linked_endpoints"]} of {s["endpoints"]} endpoints linked to code ({s["code"].get("match", "no index")})')
PY
id=$(curl -fsS "$UI/api/runtime/services" | python3 -c 'import json,sys; print([s["id"] for s in json.load(sys.stdin)["services"] if s["name"]=="shop"][0])')
python3 - "$(curl -fsS "$UI/api/runtime/services/$id")" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
for e in d["endpoints"]:
    l = e.get("link") or {}
    where = "%s:%s %s" % (l.get("file", "-"), l.get("line", ""), l.get("symbol", ""))
    print("  %-22s -> %s (%s)" % (e["name"], where, l.get("method", "not linked")))
linked = [g for g in d["logs"] if (g.get("link") or {}).get("file")]
print("  %d of %d log messages linked to the line that wrote them" % (len(linked), len(d["logs"])))
PY
echo "OK"
