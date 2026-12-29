#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Builds the engine binary from this repository and names it per branding.yaml.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
val() { awk -v k="$1" -F': *' '$1==k {sub(/ *#.*/, "", $2); print $2}' "$root/branding.yaml"; }
name="$(val binary_name)"
display="$(val display_name)"
out="${RUNNER_TEMP:-/tmp}/bin"
mkdir -p "$out"
# Modules are pinned by the committed go.sum; download and check them, never re-resolve.
cd "$root/engine"
go mod download && go mod verify
go build -trimpath -o "$out/$name" ./cmd/engine
cd - >/dev/null
echo "bin=$out/$name" >> "$GITHUB_OUTPUT"
echo "name=$name" >> "$GITHUB_OUTPUT"
echo "display=$display" >> "$GITHUB_OUTPUT"
"$out/$name" version
