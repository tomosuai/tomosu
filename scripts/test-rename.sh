#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# CI check: rename a scratch copy of the repo to a dummy name, then build and
# test it. Proves the name can be changed in one step without leftovers.
set -euo pipefail
# A test run never sends anything to the cloud (the Makefile sets the same).
export DO_NOT_TRACK=1
root="$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
# tar reads the list itself: xargs would split a long one into several archives.
git -C "$root" ls-files -z | (cd "$root" && tar --null -T - -cf -) | (cd "$tmp" && tar xf -)
cd "$tmp"
git init -q && git add -A && git -c user.name=ci -c user.email=ci@example.invalid commit -qm scratch
scripts/rename.sh acmerel
git add -A
# Quiet when it passes; on failure, show which tests failed and why.
make build test >"$tmp/rename-test.log" 2>&1 || {
  echo "rename test: build or tests failed in the renamed copy:" >&2
  grep -E -B2 -A25 '^(--- FAIL|FAIL|panic:)|cannot|undefined:' "$tmp/rename-test.log" | head -200 >&2
  exit 1
}
./bin/acmerel version | grep -q '^acmerel ' || { echo "binary did not pick up the new name" >&2; exit 1; }
./bin/acmerel --help | grep -q 'ACMEREL_RULES_DIR' || { echo "env prefix did not change" >&2; exit 1; }
echo "rename test passed"
