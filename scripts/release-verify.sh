#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Checks a published release the way a user meets it, from a clean machine rather than CI
# (docs/development.md, Checking a release candidate end to end):
#   scripts/release-verify.sh v0.1.0-rc.3
# Prints PASS or FAIL for each check and exits non-zero if any fails; the full output goes to
# release-verify-<tag>.log. Needs gh, docker (with buildx), cosign, trivy, node, curl, python3
# and mcp-publisher (brew install mcp-publisher); docker pulls need no login, so the image has to be public.
# No pipefail: several checks stop reading at the first match, and each returns its own result.
set -u
cd "$(dirname "$0")/.." || exit 1
TAG=${1:?usage: scripts/release-verify.sh <tag>}
val() { awk -v k="$1:" '$1==k{print $2}' branding.yaml; }
BIN=$(val binary_name) PRODUCT=$(val product_name) REPO="$(val org)/$(val repo)"
IMG="$(val container_registry | tr '[:upper:]' '[:lower:]')/$BIN:$TAG"
NPM_PKG=$(awk -F'"' '/"name":/{print $4; exit}' packaging/mcp/npm/package.json | sed "s/__PRODUCT__/$PRODUCT/")
NPM_VER=${TAG#v}
case "$TAG" in
  *-*) PRE=true NPM_TAG=next KIND="a pre-release" TAP="untouched by a pre-release" ;;
  *) PRE=false NPM_TAG=latest KIND="a release, and GitHub's latest" TAP="formula = the release's" ;;
esac
ROOT=$PWD
LOG="$ROOT/release-verify-$TAG.log"
DIR=$(mktemp -d)
trap 'rm -rf "$DIR"' EXIT
: >"$LOG"
fails=0
check() { # check "name" command...
  local name=$1
  shift
  echo "== $name" >>"$LOG"
  if "$@" >>"$LOG" 2>&1; then echo "PASS  $name"; else echo "FAIL  $name"; fails=$((fails + 1)); fi
}
sha256() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$(uname -m)" in x86_64 | amd64) arch=amd64 ;; *) arch=arm64 ;; esac
INIT='{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"release-verify","version":"0"}}}'
export DO_NOT_TRACK=1

assets() {
  local names
  names=$(gh release view "$TAG" --repo "$REPO" --json assets --jq '.assets[].name')
  echo "$names"
  for want in "${BIN}_${TAG}_darwin_arm64.tar.gz" "${BIN}_${TAG}_darwin_amd64.tar.gz" \
    "${BIN}_${TAG}_linux_arm64.tar.gz" "${BIN}_${TAG}_linux_amd64.tar.gz" \
    checksums.txt "$PRODUCT.mcpb" "$BIN.rb" server.json; do
    grep -qxF "$want" <<<"$names" || { echo "missing: $want"; return 1; }
  done
}
release_kind() {
  [ "$(gh release view "$TAG" --repo "$REPO" --json isPrerelease --jq .isPrerelease)" = "$PRE" ] || return 1
  if [ "$PRE" = false ]; then # a release is also GitHub's "latest"
    [ "$(gh release view --repo "$REPO" --json tagName --jq .tagName)" = "$TAG" ]
  fi
}
attest_files() {
  for f in "$DIR"/*.tar.gz "$DIR/checksums.txt" "$DIR/$PRODUCT.mcpb" "$DIR/$BIN.rb" "$DIR/server.json"; do
    gh attestation verify "$f" --repo "$REPO" >/dev/null || { echo "not attested: $f"; return 1; }
    echo "attested: ${f##*/}"
  done
}
offline_bundle() { # the release carries its attestation, for verifying without GitHub's API
  gh release download "$TAG" --repo "$REPO" --dir "$DIR" --pattern "${BIN}_${TAG}.intoto.jsonl" || return 1
  gh attestation verify "$DIR/$PRODUCT.mcpb" --bundle "$DIR/${BIN}_${TAG}.intoto.jsonl" --repo "$REPO" >/dev/null
}
sbom() { docker buildx imagetools inspect "$IMG" --format '{{ json .SBOM }}' | grep -q SPDX; }
label() {
  local want got
  want=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["name"])' "$DIR/server.json")
  got=$(docker buildx imagetools inspect "$IMG" --format '{{ json .Image }}' |
    python3 -c 'import json,sys;d=json.load(sys.stdin);d=d.get("linux/amd64",d);print(d["config"]["Labels"]["io.modelcontextprotocol.server.name"])')
  echo "server.json=$want image=$got"
  [ -n "$want" ] && [ "$want" = "$got" ]
}
image_mcp() { echo "$INIT" | docker run -i --rm -e DO_NOT_TRACK=1 "$IMG" mcp | head -1 | grep -q '"serverInfo"'; }
install_sh() {
  local b
  curl -fsSL "https://raw.githubusercontent.com/$REPO/main/scripts/install.sh" |
    HOME="$DIR/home" VERSION="$TAG" INSTALL_DIR="$DIR/bin" sh || return 1
  b="$DIR/bin/$BIN"
  "$b" version | tee /dev/stderr | grep -qF "$TAG" || return 1
  HOME="$DIR/home" "$b" scan "$ROOT/demo/shop" | tail -3
}
# Runs the extension's launcher as Claude Desktop does: in an Electron utility process, where
# descriptor 0 is empty and the messages arrive only on process.stdin.
mcpb() {
  mkdir -p "$DIR/mcpb" "$DIR/mcpb-home" && (cd "$DIR/mcpb" && unzip -q "../$PRODUCT.mcpb") || return 1
  HOME="$DIR/mcpb-home" node -e '
    const { Readable } = require("stream");
    const input = new Readable({ read() {} });
    input.push(process.argv[2] + "\n");
    setTimeout(() => input.push(null), 60000);
    Object.defineProperty(process, "stdin", { value: input });
    require(process.argv[1]);' "$DIR/mcpb/bin/run.js" "$INIT" </dev/null 2>&1 |
    grep -m1 -q '"serverInfo"'
}
npm_pkg() {
  local v
  v=$(npm view "$NPM_PKG@$NPM_TAG" version) && echo "$NPM_PKG@$NPM_TAG = $v" && [ "$v" = "$NPM_VER" ] || return 1
  npm view "$NPM_PKG@$NPM_VER" dist.attestations --json | grep -q provenance || { echo "no provenance on $NPM_PKG@$NPM_VER"; return 1; }
  # <&0: without it, bash gives a background command /dev/null for input, and the server sees EOF.
  echo "$INIT" | (HOME="$DIR/npx-home" npm_config_cache="$DIR/npm-cache" npx -y "$NPM_PKG@$NPM_VER" <&0 & p=$!; sleep 60; kill $p 2>/dev/null) 2>/dev/null |
    grep -m1 -q '"serverInfo"'
}
registry_entry() { (cd "$DIR" && mcp-publisher validate); }
tap() { # a release updates the formula in <org>/homebrew-tap; a pre-release leaves it alone
  local got
  got=$(gh api "repos/$(val org)/homebrew-tap/contents/Formula/$BIN.rb" --jq .content 2>/dev/null | base64 -d 2>/dev/null)
  if [ "$PRE" = true ]; then
    [ -z "$got" ] && echo "no formula in the tap yet" && return 0
    ! grep -qF "$TAG" <<<"$got"
  else
    diff <(echo "$got") "$DIR/$BIN.rb"
  fi
}

check "assets (4 tarballs, checksums.txt, .mcpb, formula, server.json)" assets
check "is $KIND" release_kind
gh release download "$TAG" --repo "$REPO" --dir "$DIR" --pattern '*.tar.gz' --pattern checksums.txt \
  --pattern server.json --pattern '*.mcpb' --pattern '*.rb' >>"$LOG" 2>&1
check "checksums" bash -c "cd '$DIR' && $(declare -f sha256); sha256 -c checksums.txt"
check "provenance: tarballs, checksums.txt, .mcpb, formula, server.json" attest_files
check "provenance bundle attached, and the .mcpb verifies against it offline" offline_bundle
check "provenance: image" gh attestation verify "oci://$IMG" --repo "$REPO"
check "cosign signature on the image" cosign verify "$IMG" \
  --certificate-identity-regexp "^https://github.com/$REPO/.github/workflows/release.yml@refs/tags/v" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
check "SBOM on the image" sbom
check "image label io.modelcontextprotocol.server.name = server.json name" label
# Accepted findings, each with its reason and an expiry, are in .trivyignore.yaml.
check "trivy: no CRITICAL in the image" trivy image --quiet --severity CRITICAL --exit-code 1 --ignorefile .trivyignore.yaml "$IMG"
trivy image --quiet --severity HIGH "$IMG" >>"$LOG" 2>&1 # HIGH findings are for reading, not failing
check "image: MCP handshake" image_mcp
check "install.sh $TAG on $os/$arch, then version and scan" install_sh
check "Claude Desktop extension starts (utility-process stdin)" mcpb
check "npm $NPM_PKG@$NPM_TAG = $NPM_VER, with provenance, and npx starts it" npm_pkg
check "server.json is valid for the MCP Registry" registry_entry
check "Homebrew tap $TAP" tap
echo "$fails failed; full output: $LOG"
[ "$fails" = 0 ]
