#!/bin/sh
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0
#
# The demo images install from requirements.lock, not from the file that names
# the versions. Fail when a pinned version there is missing from the lock, so an
# update that changes one file and not the other can't pass without testing anything.
# Regenerate a lock with the command written at the top of it.
set -eu
cd "$(dirname "$0")/.."
status=0
for pair in demo/requirements.txt:demo/requirements.lock demo/litellm/requirements.in:demo/litellm/requirements.lock; do
  src=${pair%%:*}; lock=${pair#*:}
  # name==version lines only; names compared lower-case with _ as -, extras dropped
  for pin in $(sed -n 's/^\([A-Za-z0-9._-]*\)\(\[[^]]*\]\)\{0,1\}==\([^ ;#]*\).*/\1==\3/p' "$src" | tr 'A-Z_' 'a-z-'); do
    if ! tr 'A-Z_' 'a-z-' < "$lock" | grep -q "^${pin} "; then
      echo "$src pins $pin, but $lock does not: regenerate $lock (the command is at its top)"
      status=1
    fi
  done
done
[ "$status" = 0 ] && echo "demo locks match their pins"
exit "$status"
