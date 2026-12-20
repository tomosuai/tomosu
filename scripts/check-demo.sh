#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Waits until the running demo shows live traffic linked to code, then prints
# a summary. Exits non-zero if that doesn't happen within the time limit.
# Used by CI and by docs/try-it (optional check).
set -euo pipefail
UI="${UI:-http://127.0.0.1:7600}"
LIMIT="${LIMIT:-420}"
# Answers go to Python through files: the findings list can pass 128 KB, the most one
# command-line argument may hold on Linux ("Argument list too long").
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
start=$(date +%s)
echo "waiting for the engine at $UI to link live traffic to code (up to ${LIMIT}s)..."
while true; do
  if curl -fsS "$UI/api/runtime/services" -o "$tmp/services.json" 2>/dev/null && python3 - "$tmp/services.json" <<'PY'
import json, sys
svcs = {s["name"]: s for s in json.load(open(sys.argv[1]))["services"]}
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
curl -fsS "$UI/api/runtime/services" -o "$tmp/services.json"
python3 - "$tmp/services.json" <<'PY'
import json, sys
for s in json.load(open(sys.argv[1]))["services"]:
    print(f'{s["name"]:>9}: {s["requests"]} requests, {s["linked_endpoints"]} of {s["endpoints"]} endpoints linked to code ({s["code"].get("match", "no index")})')
PY
id=$(curl -fsS "$UI/api/runtime/services" | python3 -c 'import json,sys; print([s["id"] for s in json.load(sys.stdin)["services"] if s["name"]=="shop"][0])')
curl -fsS "$UI/api/runtime/services/$id" -o "$tmp/service.json"
python3 - "$tmp/service.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
for e in d["endpoints"]:
    l = e.get("link") or {}
    where = "%s:%s %s" % (l.get("file", "-"), l.get("line", ""), l.get("symbol", ""))
    print("  %-22s -> %s (%s)" % (e["name"], where, l.get("method", "not linked")))
linked = [g for g in d["logs"] if (g.get("link") or {}).get("file")]
print("  %d of %d log messages linked to the line that wrote them" % (len(linked), len(d["logs"])))
PY

# Runtime findings: the planted problems must show up as signals from the
# rules matrix, each traced to the function that causes it.
echo "waiting for runtime findings (up to ${LIMIT}s)..."
expect='R11.dependency-error-share:checkout R11.retry-amplification:checkout E18.openai-429-rate.runtime:summarize R08.repeated-query-per-request:orders E02.http-500.runtime:charge'
start=$(date +%s)
while true; do
  curl -fsS "$UI/api/runtime/findings?status=active" -o "$tmp/findings.json" 2>/dev/null || echo '{"findings":[]}' >"$tmp/findings.json"
  if missing=$(python3 - "$tmp/findings.json" "$expect" <<'PY'
import json, sys
fs = json.load(open(sys.argv[1]))["findings"] or []
got = {f["check_id"] + ":" + f["location"].get("symbol", "") for f in fs}
missing = [e for e in sys.argv[2].split() if not any(a in got for a in e.split("|"))]
print(" ".join(missing))
sys.exit(1 if missing else 0)
PY
  ); then break; fi
  if (( $(date +%s) - start > LIMIT )); then
    echo "FAILED: runtime findings missing after ${LIMIT}s: $missing"; exit 1
  fi
  sleep 10
done
# Recommendations: code findings joined with production. Each planted
# problem that has a paired production signal must be labeled
# Pre-merge + Runtime; drop-in fixes must be ready where a template exists.
# The runtime investigation may also route signals on
# /quote and /notify to the code findings there, so either label is right
# ("a|b" accepts either). A signal no rule explains keeps guidance and its
# suspects (no model in CI, so no agent draft).
echo "waiting for Pre-merge + Runtime findings (up to ${LIMIT}s)..."
want='pre-merge+runtime:01.retry-backoff:checkout:template pre-merge+runtime:22.retry-repeats-one-time-action:checkout:template pre-merge+runtime:13.n-plus-one:orders:guidance pre-merge+runtime:E18.openai-429-rate.pre-merge:summarize:guidance pre-merge:01.external-call-timeouts:quote:template|pre-merge+runtime:01.external-call-timeouts:quote:template pre-merge:27.failure-branch-no-signal:notify:template|pre-merge+runtime:27.failure-branch-no-signal:notify:template runtime:E02.http-500.runtime:charge:guidance'
start=$(date +%s)
while true; do
  curl -fsS "$UI/api/findings" -o "$tmp/findings.json" 2>/dev/null || echo '{"findings":[]}' >"$tmp/findings.json"
  if missing=$(python3 - "$tmp/findings.json" "$want" <<'PY'
import json, sys
fs = json.load(open(sys.argv[1]))["findings"] or []
got = {"%s:%s:%s:%s" % (f["origin"], f["check_id"], f["location"].get("symbol", ""), (f.get("fix") or {}).get("kind", "-")) for f in fs}
missing = [e for e in sys.argv[2].split() if not any(a in got for a in e.split("|"))]
print(" ".join(missing))
sys.exit(1 if missing else 0)
PY
  ); then break; fi
  if (( $(date +%s) - start > LIMIT )); then
    echo "FAILED: findings missing after ${LIMIT}s: $missing"; exit 1
  fi
  sleep 10
done
curl -fsS "$UI/api/findings" -o "$tmp/findings.json"
python3 - "$tmp/findings.json" <<'PY'
import json, sys
fs = json.load(open(sys.argv[1]))["findings"] or []
labels = {}
for f in fs:
    labels[f["origin"]] = labels.get(f["origin"], 0) + 1
print("%d open findings: %s" % (len(fs), ", ".join("%d %s" % (n, o) for o, n in sorted(labels.items()))))
for f in fs:
    if f["origin"] != "runtime":
        fix = (f.get("fix") or {}).get("kind", "-")
        print("  %-18s %-36s %-14s fix: %s" % (f["origin"], f["check_id"], f["location"].get("symbol", ""), fix))
PY

# Accept needs the UI token and returns the change; Reject hides a finding.
TOKEN="${TOKEN:-demo-token-change-me}"
id=$(curl -fsS "$UI/api/findings?view=seen" | python3 -c 'import json,sys; print([f["id"] for f in json.load(sys.stdin)["findings"] if f["check_id"]=="01.retry-backoff" and f["location"]["symbol"]=="checkout"][0])')
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$UI/api/findings/$id/accept" -d token=wrong-token-0000000)
[ "$code" = 401 ] || { echo "FAILED: accept without the token answered $code"; exit 1; }
# Read the whole answer first: piping it into grep -q lets grep stop early, and curl then fails
# with "Failed writing body", which pipefail turns into a failed check even though the change was there.
accepted=$(curl -fsS -X POST "$UI/api/findings/$id/accept" -H "Authorization: Bearer $TOKEN")
grep -q 'time.sleep(' <<<"$accepted" || { echo "FAILED: accept did not return the change"; exit 1; }
rid=$(curl -fsS "$UI/api/findings?view=all-with-rejected" | python3 -c 'import json,sys; print([f["id"] for f in json.load(sys.stdin)["findings"] if f["check_id"]=="24.expiry-stampede"][0])')
curl -fsS -X POST "$UI/api/findings/$rid/reject" -H "Authorization: Bearer $TOKEN" -d reason=handled-elsewhere >/dev/null
# Same as above: read each answer whole before grep, or pipefail can turn an early grep exit into a
# false pass (line 1, the finding is still open) or a false failure (line 2).
open_now=$(curl -fsS "$UI/api/findings")
if grep -q "$rid" <<<"$open_now"; then echo "FAILED: rejected finding still open"; exit 1; fi
rejected_now=$(curl -fsS "$UI/api/findings?view=rejected")
grep -q "$rid" <<<"$rejected_now" || { echo "FAILED: rejected finding not in the rejected view"; exit 1; }
echo "accept and reject work"
echo "OK"
