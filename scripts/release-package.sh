#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# Packages a release binary with its legal files as <binary>_<version>_<os>_<arch>.tar.gz
# in the repository root. Run after make snapshot-release (or snapshot-signed) and make third-party-licenses.
# Used by .github/workflows/release-build.yml (for release.yml and release-dryrun.yml).
#   scripts/release-package.sh v0.1.0 linux amd64
set -euo pipefail
version=${1:?usage: scripts/release-package.sh <version> <os> <arch>}
os=${2:?usage: scripts/release-package.sh <version> <os> <arch>}
arch=${3:?usage: scripts/release-package.sh <version> <os> <arch>}
cd "$(dirname "$0")/.."
bin=$(awk '/^binary_name:/{print $2}' branding.yaml)
dir="${bin}_${version}_${os}_${arch}"
mkdir "$dir"
cp "bin/$bin" LICENSE ADDITIONAL-TERMS.md TRADEMARKS.md NOTICE README.md dist/THIRD_PARTY_LICENSES "$dir/"
cp rules/LICENSE "$dir/LICENSE-rules" # the embedded community rules are Apache-2.0
tar -czf "$dir.tar.gz" "$dir"
echo "$dir.tar.gz"
