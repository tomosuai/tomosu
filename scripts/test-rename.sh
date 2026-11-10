#!/usr/bin/env bash
# CI check: rename a scratch copy of the repo to a dummy name, then build and
# test it. Proves the name can be changed in one step without leftovers.
set -euo pipefail
root="$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
git -C "$root" ls-files -z | (cd "$root" && xargs -0 tar cf -) | (cd "$tmp" && tar xf -)
[ -f "$root/engine/go.sum" ] && cp "$root/engine/go.sum" "$tmp/engine/go.sum"
cd "$tmp"
git init -q && git add -A && git -c user.name=ci -c user.email=ci@example.invalid commit -qm scratch
scripts/rename.sh acmerel
git add -A
make build test >/dev/null
./bin/acmerel version | grep -q '^acmerel ' || { echo "binary did not pick up the new name" >&2; exit 1; }
./bin/acmerel --help | grep -q 'ACMEREL_RULES_DIR' || { echo "env prefix did not change" >&2; exit 1; }
echo "rename test passed"
