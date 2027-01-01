#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Builds the MCP install packages for a release from packaging/mcp, with the
# names in branding.yaml and the release's checksums:
#   <out>/npm/                  the npm package (npx -y @<product>/mcp)
#   <out>/<product>.mcpb        the Claude Desktop extension
#   <out>/<binary>.rb           the Homebrew formula
#   <out>/server.json           the MCP Registry entry
# Used by .github/workflows/release-build.yml; runs anywhere with bash, sed and zip.
#   scripts/mcp-packages.sh v0.1.0 out/checksums.txt dist/mcp
set -euo pipefail
version=${1:?usage: scripts/mcp-packages.sh <version> <checksums.txt> <out-dir>}
sums=${2:?usage: scripts/mcp-packages.sh <version> <checksums.txt> <out-dir>}
out=${3:?usage: scripts/mcp-packages.sh <version> <checksums.txt> <out-dir>}
cd "$(dirname "$0")/.."
val() { awk -v k="$1:" '$1==k{print $2}' branding.yaml; }
product=$(val product_name) display=$(val display_name) binary=$(val binary_name)
org=$(val org) repo="$(val org)/$(val repo)" prefix=$(val env_prefix) config=$(val config_dir)
image="$(val container_registry | tr '[:upper:]' '[:lower:]')/$binary"
npmver=${version#v}
class=$(echo "$binary" | awk '{print toupper(substr($0,1,1)) substr($0,2)}')
sha() {
  awk -v f="${binary}_${version}_$1.tar.gz" '$2==f{print $1}' "$sums"
}
fill() {
  sed -e "s|__BINARY__|$binary|g" -e "s|__VERSION__|$version|g" -e "s|__NPM_VERSION__|$npmver|g" \
    -e "s|__PRODUCT__|$product|g" -e "s|__DISPLAY__|$display|g" -e "s|__REPO__|$repo|g" -e "s|__ORG__|$org|g" \
    -e "s|__ENV_PREFIX__|$prefix|g" -e "s|__CONFIG_DIR__|$config|g" -e "s|__IMAGE__|$image|g" -e "s|__CLASS__|$class|g" \
    -e "s|__SHA_darwin_arm64__|$(sha darwin_arm64)|g" -e "s|__SHA_darwin_amd64__|$(sha darwin_amd64)|g" \
    -e "s|__SHA_linux_arm64__|$(sha linux_arm64)|g" -e "s|__SHA_linux_amd64__|$(sha linux_amd64)|g" "$1"
}
for plat in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do
  [ -n "$(sha "$plat")" ] || { echo "no checksum for ${binary}_${version}_${plat}.tar.gz in $sums" >&2; exit 1; }
done
rm -rf "$out" && mkdir -p "$out/npm/bin"
fill packaging/mcp/npm/bin/run.js > "$out/npm/bin/run.js" && chmod 755 "$out/npm/bin/run.js"
fill packaging/mcp/npm/package.json > "$out/npm/package.json"
fill packaging/mcp/npm/README.md > "$out/npm/README.md"
cp packaging/LICENSE "$out/npm/LICENSE"
fill packaging/mcp/server.json > "$out/server.json"
fill packaging/mcp/homebrew.rb > "$out/$binary.rb"
# The Claude Desktop extension: the same launcher, with its manifest.
mkdir -p "$out/mcpb/bin"
cp "$out/npm/bin/run.js" "$out/mcpb/bin/run.js"
fill packaging/mcp/mcpb/manifest.json > "$out/mcpb/manifest.json"
cp packaging/LICENSE "$out/mcpb/LICENSE"
(cd "$out/mcpb" && zip -qr "../$product.mcpb" manifest.json LICENSE bin)
rm -rf "$out/mcpb"
if grep -rn '__[A-Z_]*__' "$out" --include=*.js --include=*.json --include=*.rb --include=*.md; then
  echo "placeholders left unfilled" >&2
  exit 1
fi
echo "$out"
