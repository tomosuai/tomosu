#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Writes the licence and notice texts of everything compiled into the engine
# binary that is not this project's own code: every third-party Go module
# (including the C sources some of them carry, such as the tree-sitter
# grammars and SQLite) and the Go standard library.
#
#   scripts/third-party-licenses.sh [out]     (default: dist/THIRD_PARTY_LICENSES)
#
# Reads the module cache, so run `make deps` first. The module list is the
# one for the current GOOS/GOARCH (set them to produce another platform's).
# Fails if a module has no licence file, so a new dependency without one is
# caught in CI rather than at release time.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
out="${1:-$root/dist/THIRD_PARTY_LICENSES}"
case "$out" in /*) ;; *) out="$PWD/$out" ;; esac
bin=$(awk '/^binary_name:/{sub(/^[^:]*: */,""); sub(/ +#.*/,""); print}' "$root/branding.yaml")

cd "$root/engine"
# One line per module the binary links: path, version, directory in the module cache.
# A replaced module is reported as its replacement, which is what is compiled in.
mods=$(go list -deps -f '{{if not .Standard}}{{with .Module}}{{if not .Main}}{{with .Replace}}{{.Path}}	{{.Version}}	{{.Dir}}{{else}}{{.Path}}	{{.Version}}	{{.Dir}}{{end}}{{end}}{{end}}{{end}}' ./cmd/engine | sort -u)
goroot=$(go env GOROOT)
gover=$(go env GOVERSION)
# Some packagers (Homebrew) keep the Go licence one level above GOROOT.
gofiles=()
for f in "$goroot/LICENSE" "$goroot/PATENTS"; do
  [ -f "$f" ] || f="$(dirname "$goroot")/$(basename "$f")"
  [ -f "$f" ] && gofiles+=("$f")
done
[ ${#gofiles[@]} -gt 0 ] || { echo "the Go licence is not in $goroot; install Go from go.dev/dl" >&2; exit 1; }

licence_files() {
  find "$1" -maxdepth 1 -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \
    -o -iname 'unlicen[cs]e*' -o -iname 'patents*' \) ! -iname '*.go' | sort
}

missing=""
tmp=$(mktemp); trap 'rm -f "$tmp"' EXIT
{
  echo "Third-party software in $bin"
  echo
  echo "The $bin binary includes the software below, under the licences that follow."
  echo "This project's own licence is in LICENSE, and its notices in NOTICE."
  echo "Platform: $(go env GOOS)/$(go env GOARCH)"
  echo
  echo "  Go standard library $gover"
  while IFS=$'\t' read -r path version _; do
    [ -n "$path" ] && echo "  $path ${version:-(local)}"
  done <<<"$mods"

  section() {
    echo
    echo "================================================================================"
    echo "$1"
    for f in "${@:2}"; do
      echo "--- $(basename "$f")"
      echo
      cat "$f"
      echo
    done
  }

  section "Go standard library $gover" "${gofiles[@]}"
  while IFS=$'\t' read -r path version dir; do
    [ -n "$path" ] || continue
    [ -d "$dir" ] || { echo "module $path $version is not in the module cache; run make deps" >&2; exit 1; }
    files=()
    while IFS= read -r f; do files+=("$f"); done < <(licence_files "$dir")
    if [ ${#files[@]} -eq 0 ]; then missing="$missing $path@$version"; continue; fi
    section "$path ${version:-(local)}" "${files[@]}"
  done <<<"$mods"
} >"$tmp"

if [ -n "$missing" ]; then
  echo "no licence file found for:$missing" >&2
  echo "check each module's licence and record it before adding it as a dependency" >&2
  exit 1
fi
mkdir -p "$(dirname "$out")"
chmod 0644 "$tmp"   # mktemp makes it private; it ships to everyone
mv "$tmp" "$out"
echo "wrote $out (Go and $(grep -c . <<<"$mods") modules)"
