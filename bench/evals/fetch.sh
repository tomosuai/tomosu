#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

# Fetches the eval corpus (bench/evals/corpus.yaml) into a cache folder,
# each repository at its pinned commit. Safe to run again: repositories
# already at their commit are left alone.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
cache="${1:-$here/../../.cache/evals/corpus}"
mkdir -p "$cache"
python3 - "$here/corpus.yaml" <<'PY' | while read -r name url commit; do
import sys, yaml
for r in yaml.safe_load(open(sys.argv[1]))["repos"]:
    print(r["name"], r["url"], r["commit"])
PY
  dir="$cache/$name"
  if [ -d "$dir/.git" ] && [ "$(git -C "$dir" rev-parse HEAD 2>/dev/null)" = "$commit" ]; then
    echo "ok      $name"
    continue
  fi
  mkdir -p "$dir"
  git -C "$dir" init -q
  git -C "$dir" fetch -q --depth 1 "$url" "$commit"
  git -C "$dir" checkout -q --detach FETCH_HEAD
  echo "fetched $name @ ${commit:0:12}"
done
