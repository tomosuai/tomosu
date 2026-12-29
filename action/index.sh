#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Builds a packaged code index for this commit and pushes it to the
# customer's storage. Credentials come from the job's environment.
set -euo pipefail
if [ -z "${INPUT_STORE:-}" ]; then
  echo "::error::the index mode needs a store (s3://, gs://, azblob:// or a folder)"
  exit 2
fi
dir="${RUNNER_TEMP:-/tmp}/index"
rm -rf "$dir"
args=(--pack --out "$dir")
IFS=',' read -ra svcs <<< "${INPUT_SERVICE:-}"
for s in "${svcs[@]}"; do
  s="$(echo "$s" | xargs)"
  [ -n "$s" ] && args+=(--service "$s")
done
[ -n "${INPUT_VERSION:-}" ] && args+=(--version "$INPUT_VERSION")
if [ -n "${INPUT_SIGN_KEY:-}" ]; then
  key="${RUNNER_TEMP:-/tmp}/index-sign-key.json"
  # Remove the private key however the script ends (set -e stops at the
  # first failure; persistent runners keep RUNNER_TEMP between jobs).
  trap 'rm -f "$key"' EXIT
  umask 077
  printf '%s' "$INPUT_SIGN_KEY" > "$key"
  args+=(--sign-key "$key")
fi
"$BIN" index "${args[@]}" "$INPUT_PATH"
if [ -n "${key:-}" ]; then rm -f "$key"; fi
"$BIN" index push --to "$INPUT_STORE" "$dir"
echo "manifest=$(ls "$dir"/*.manifest.json | head -n1)" >> "$GITHUB_OUTPUT"
