#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Posts one summary comment on the pull request and updates it on later
# pushes (found by a hidden marker), instead of adding a new comment each time.
set -euo pipefail
body="$(python3 "$(dirname "$0")/comment.py" "$REPORT" "${NAME:-Reliability}")"
marker="<!-- reliability-scan-summary -->"
id=$(gh api "repos/$REPO/issues/$PR/comments" --paginate --jq ".[] | select(.body | contains(\"$marker\")) | .id" | head -n1 || true)
if [ -n "$id" ]; then
  gh api -X PATCH "repos/$REPO/issues/comments/$id" -f body="$body" >/dev/null
else
  gh api -X POST "repos/$REPO/issues/$PR/comments" -f body="$body" >/dev/null
fi
