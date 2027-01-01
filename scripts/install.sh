#!/bin/sh
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Installs the latest tomosu release (or VERSION=v0.1.0) for this computer:
# downloads it from GitHub, checks it against the release's checksums.txt,
# and puts the binary in INSTALL_DIR (default ~/.local/bin, or
# /usr/local/bin when run as root). Then:  tomosu mcp install claude-code
#   curl -fsSL https://raw.githubusercontent.com/tomosuai/tomosu/main/scripts/install.sh | sh
# The names below are written by scripts/rename.sh; keep them in step with branding.yaml.
# Everything runs from main, called on the last line, so a download cut short runs nothing.
set -eu
BINARY=tomosu
REPO=tomosuai/tomosu

say() { printf '%s\n' "$*" >&2; }
fail() { say "error: $*"; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is needed"; }
fetch() { curl --proto '=https' --tlsv1.2 --retry 3 -fsSL "$@"; }

main() {
need curl
need tar
case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) fail "no release for $(uname -s) yet; on Windows use WSL, or Docker" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) fail "no release for $(uname -m)" ;;
esac
version=${VERSION:-}
if [ -z "$version" ]; then
  version=$(fetch -I -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" | sed 's|.*/tag/||')
  case "$version" in v*) ;; *) fail "could not find the latest release" ;; esac
fi
name="${BINARY}_${version}_${os}_${arch}"
base="https://github.com/$REPO/releases/download/$version"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
say "downloading $name.tar.gz"
fetch -o "$tmp/$name.tar.gz" "$base/$name.tar.gz"
fetch -o "$tmp/checksums.txt" "$base/checksums.txt"
want=$(awk -v f="$name.tar.gz" '$2==f{print $1}' "$tmp/checksums.txt")
if command -v sha256sum >/dev/null 2>&1; then
  got=$(sha256sum "$tmp/$name.tar.gz" | awk '{print $1}')
else
  got=$(shasum -a 256 "$tmp/$name.tar.gz" | awk '{print $1}')
fi
[ -n "$want" ] && [ "$want" = "$got" ] || fail "checksum mismatch for $name.tar.gz: nothing was installed"
tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
# Run it before installing it: an older system fails here, with nothing changed.
"$tmp/$name/$BINARY" version >/dev/null 2>&1 ||
  fail "$BINARY $version does not run on this computer: it needs macOS 13 or later, or Linux with glibc 2.34 or later (RHEL 9, Ubuntu 22.04, Debian 12 and newer; not Alpine). Docker works anywhere: docker run -i --rm ghcr.io/tomosuai/tomosu mcp. Nothing was installed"
dir=${INSTALL_DIR:-}
if [ -z "$dir" ]; then
  if [ "$(id -u)" = 0 ]; then dir=/usr/local/bin; else dir="$HOME/.local/bin"; fi
fi
mkdir -p "$dir"
cp "$tmp/$name/$BINARY" "$dir/$BINARY.new"
chmod 755 "$dir/$BINARY.new"
mv "$dir/$BINARY.new" "$dir/$BINARY"
say "installed $("$dir/$BINARY" version | head -n1) in $dir"
case ":$PATH:" in *":$dir:"*) ;; *) say "add $dir to your PATH" ;; esac
say "connect your assistant: $BINARY mcp install claude-code   (or claude-desktop, cursor, vscode)"
}

main "$@"
