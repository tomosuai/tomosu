#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Checks a binary built by make snapshot-release or snapshot-signed: a scan of demo/shop reports
# the community rules of this version. No model calls, as in make scan-smoke.
# Used by .github/workflows/release-build.yml (for release.yml and release-dryrun.yml).
#   scripts/release-smoke.sh v0.1.0
set -euo pipefail
version=${1:?usage: scripts/release-smoke.sh <version>}
cd "$(dirname "$0")/.."
bin=$(awk '/^binary_name:/{print $2}' branding.yaml)
prefix=$(awk '/^env_prefix:/{print $2}' branding.yaml)
last=$(env "${prefix}LLM_ENABLED=false" "./bin/$bin" scan demo/shop | tail -1)
echo "$last"
if ! grep -qF "rules community/$version" <<<"$last"; then
  echo "::error::bin/$bin does not report the community rules $version"
  exit 1
fi
