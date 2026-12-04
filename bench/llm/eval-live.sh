#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

# Runs the model-assist benchmark scan against your own model and prints the
# summary. Settings come from .env or TOMOSU_LLM_* (see `config init --env`).
set -euo pipefail
# A test run never sends anything to the cloud (the Makefile sets the same).
export DO_NOT_TRACK=1
export TOMOSU_SIGNALS_ON_EXIT=0
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
bin="${BIN:-$root/bin/tomosu}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cp "$root/demo/shop/app.py" "$here/fixtures/inventory.py" "$work/"
export TOMOSU_LLM_SHOW_SUGGESTED="${TOMOSU_LLM_SHOW_SUGGESTED:-true}"
export TOMOSU_LLM_MAX_FUNCTIONS="${TOMOSU_LLM_MAX_FUNCTIONS:-10}"
if [ "${TOMOSU_LLM_ENABLED:-}" != "true" ] && ! grep -qs '^TOMOSU_LLM_ENABLED=true' "$root/.env"; then
  echo "make eval-live needs your own model: set TOMOSU_LLM_ENABLED=true and the provider, model and key (see: $bin config init --env)" >&2
  exit 2
fi
cd "$root"
"$bin" scan "$work" --rules "$root/rules" --data-dir "$work/data" --format json --out "$work/report.json" || true
python3 - "$work/report.json" <<'PY'
import json, sys
r = json.load(open(sys.argv[1]))
m = r.get("model") or {}
print(m.get("summary_line", "model assist did not run"))
fs = r["findings"]
tmpl = [f for f in fs if (f.get("fix") or {}).get("kind") == "template"]
conf = [f for f in tmpl if (f.get("model") or {}).get("verdict") == "confirmed"]
guid = [f for f in fs if not f["check_id"].startswith("ai.") and (f.get("fix") or {}).get("kind") in ("guidance", "ai-draft")]
draft = [f for f in guid if f["fix"]["kind"] == "ai-draft"]
ai = [f for f in fs if f["check_id"].startswith("ai.")]
planted = {("inventory.py", "reserve"), ("inventory.py", "export_report")}
found = {(f["location"]["file"], f["location"].get("symbol")) for f in ai} & planted
fp = [f for f in ai if (f["location"]["file"], f["location"].get("symbol")) not in planted]
print(f"case 1: {len(conf)}/{len(tmpl)} template-fix findings confirmed")
print(f"case 2: {len(draft)}/{len(guid)} guidance findings got a verified draft")
print(f"case 3: {len(found)}/{len(planted)} planted problems found, {len(fp)} other AI-suggested findings")
PY
