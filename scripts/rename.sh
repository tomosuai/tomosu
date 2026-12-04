#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Rename the product in one step.
#   scripts/rename.sh <new-name> [Display Name]
# Updates branding.yaml, rewrites every tracked occurrence of the old name
# (lowercase, Capitalized, UPPERCASE), and fails if any occurrence remains.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

new="${1:-}"; [ -n "$new" ] || { echo "usage: $0 <new-name> [Display Name]" >&2; exit 2; }
[[ "$new" =~ ^[a-z][a-z0-9-]*$ ]] || { echo "name must be lowercase letters, digits or dashes" >&2; exit 2; }
old=$(awk '/^product_name:/{sub(/^[^:]*: */,""); sub(/ +#.*/,""); print}' branding.yaml)
oldDisplay=$(awk '/^display_name:/{sub(/^[^:]*: */,""); sub(/ +#.*/,""); print}' branding.yaml)
[ "$old" != "$new" ] || { echo "already named $new"; exit 0; }
newDisplay="${2:-$(tr '[:lower:]' '[:upper:]' <<<"${new:0:1}")${new:1}}"
newUpper=$(tr '[:lower:]-' '[:upper:]_' <<<"$new")
oldUpper=$(tr '[:lower:]-' '[:upper:]_' <<<"$old")

# Files to rewrite: tracked text files, excluding checksums.
# Built with a read loop rather than mapfile, which needs bash 4 (macOS ships 3.2).
files=()
while IFS= read -r f; do files+=("$f"); done < <(git ls-files | grep -v -E '(^|/)go\.sum$' | while read -r f; do
  [ -f "$f" ] && grep -Iq . "$f" 2>/dev/null && echo "$f"; done)
[ ${#files[@]} -gt 0 ] || { echo "no tracked text files to rewrite" >&2; exit 1; }

# GNU sed takes -i, BSD/macOS sed needs -i with an argument, or it eats the
# following -e as a backup suffix. Both preserve the file's mode.
if sed --version >/dev/null 2>&1; then inplace=(-i); else inplace=(-i ''); fi

for f in "${files[@]}"; do
  sed "${inplace[@]}" -e "s/${oldDisplay}/${newDisplay}/g" -e "s/${oldUpper}/${newUpper}/g" -e "s/${old}/${new}/g" "$f"
done

# Paths: tracked files and folders whose names hold the old name (for
# example engine/cmd/<old>-pro and pro/<old>-pro_<os>_<arch>) move with it,
# since the code now refers to them by the new name.
while IFS= read -r f; do
  dest="${f//${old}/${new}}"
  mkdir -p "$(dirname "$dest")"
  git mv -k "$f" "$dest"
done < <(git ls-files | grep -F -- "$old" || true)

# Leftover check: the old name must be gone everywhere.
if left=$( (git grep -n -I -i -e "$old" -- . ':!*go.sum'; git ls-files | grep -F -- "$old") 2>/dev/null) && [ -n "$left" ]; then
  echo "rename incomplete; '$old' still appears in:" >&2
  echo "$left" | head -20 >&2
  exit 1
fi
echo "renamed $old -> $new ($newDisplay, ${newUpper}_*)"
echo "next: review 'git diff', then make build test"
