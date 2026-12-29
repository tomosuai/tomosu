#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Pre-merge scan: SARIF for code scanning, JSON for the PR comment. Findings
# are limited to the lines a pull request changes. No runtime evidence is
# used here, so nothing from production can reach a public repository.
set -euo pipefail
base="${INPUT_BASE:-}"
if [ -z "$base" ] && [ -n "${BASE_REF:-}" ]; then
  base="origin/$BASE_REF"
  git fetch --no-tags --depth=200 origin "$BASE_REF" >/dev/null 2>&1 || true
fi
diff=()
[ -n "$base" ] && diff=(--diff "$base")
dir="${RUNNER_TEMP:-/tmp}/scan"
mkdir -p "$dir"
"$BIN" scan "${diff[@]}" --format sarif --out "$dir/results.sarif" "$INPUT_PATH"
"$BIN" scan "${diff[@]}" --format json --out "$dir/results.json" "$INPUT_PATH"
"$BIN" scan "${diff[@]}" "$INPUT_PATH" || true
n=$(python3 -c 'import json,sys; print(len(json.load(open(sys.argv[1]))["findings"]))' "$dir/results.json")
{
  echo "findings=$n"
  echo "sarif=$dir/results.sarif"
  echo "json=$dir/results.json"
} >> "$GITHUB_OUTPUT"
if [ "${FAIL_ON_FINDINGS:-false}" = "true" ] && [ "$n" -gt 0 ]; then
  echo "::error::$n reliability findings on changed lines"
  exit 1
fi
