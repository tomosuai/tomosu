#!/usr/bin/env bash
# Builds the engine binary from this repository and names it per branding.yaml.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
val() { awk -v k="$1" -F': *' '$1==k {sub(/ *#.*/, "", $2); print $2}' "$root/branding.yaml"; }
name="$(val binary_name)"
display="$(val display_name)"
out="${RUNNER_TEMP:-/tmp}/bin"
mkdir -p "$out"
# go.sum is not committed: resolve modules (verified against sum.golang.org)
# when the first build cannot.
cd "$root/engine"
go build -trimpath -o "$out/$name" ./cmd/engine 2>/dev/null || { go mod tidy && go build -trimpath -o "$out/$name" ./cmd/engine; }
cd - >/dev/null
echo "bin=$out/$name" >> "$GITHUB_OUTPUT"
echo "name=$name" >> "$GITHUB_OUTPUT"
echo "display=$display" >> "$GITHUB_OUTPUT"
"$out/$name" version
