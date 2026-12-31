#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Pins every base image in the Dockerfiles to its current digest
# (FROM image:tag@sha256:...), so a build always uses the exact image that
# was reviewed. Dependabot (docker ecosystem) then proposes new digests
# weekly. Needs Docker with buildx and access to the registries.
#
#   scripts/pin-images.sh          # pin
#   scripts/pin-images.sh --check  # fail if an image is not pinned
set -euo pipefail
cd "$(dirname "$0")/.."
files=(Dockerfile demo/Dockerfile demo/litellm/Dockerfile)
check=false
[ "${1:-}" = "--check" ] && check=true
status=0
for f in "${files[@]}"; do
  stages=" "
  while read -r line; do
    ref=$(echo "$line" | awk '{print $2}')
    name=$(echo "$line" | awk 'tolower($3)=="as"{print $4}')
    # Not registry images, so nothing to pin: Docker's empty base, and earlier stages of this file.
    skip=false
    case "$ref" in scratch|*@sha256:*) skip=true ;; esac
    case "$stages" in *" $ref "*) skip=true ;; esac
    [ -n "$name" ] && stages="$stages$name "
    $skip && continue
    if $check; then
      echo "not pinned: $f: $ref"
      status=1
      continue
    fi
    digest=$(docker buildx imagetools inspect "$ref" --format '{{json .Manifest}}' | python3 -c 'import json,sys; print(json.load(sys.stdin)["digest"])')
    echo "$f: $ref -> $ref@$digest"
    python3 - "$f" "$ref" "$digest" <<'PY'
import sys
path, ref, digest = sys.argv[1:]
s = open(path).read()
s = s.replace("FROM " + ref + " ", "FROM " + ref + "@" + digest + " ", 1).replace("FROM " + ref + "\n", "FROM " + ref + "@" + digest + "\n", 1)
open(path, "w").write(s)
PY
  done < <(grep -E '^FROM ' "$f")
done
exit $status
