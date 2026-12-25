#!/usr/bin/env python3
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

"""Fails if a tracked file names a private Tomosu project or service.

The names themselves are not written here: this repository is meant to be
public, and a list of private names in it would publish them. Each name is
kept as the SHA-256 of its lowercase letters and digits ("acme-billing",
"AcmeBilling" and "ACME_BILLING" all become "acmebilling"). Every tracked text
file, and every path, is split into words, camelCase and - _ joins included,
and each run of up to four word parts is compared against the fingerprints.

Fingerprints keep the names out of plain text, search results and casual
reading. They do not make a name secret: a short name can be found by hashing
every word of that length (all five-letter words take seconds).

Add a name:    printf %s acmebilling | sha256sum   (macOS: shasum -a 256)
Allow a line:  add (path, fingerprint, reason) to ALLOWED.

    scripts/check-private-names.py           # check the tracked files
    scripts/check-private-names.py FILE...   # check these files only
"""

import hashlib
import re
import subprocess
import sys

# sha256 of each private name, lowercase, with - and _ removed.
PRIVATE = {
    "07b861117b8a9fa508fa667521e5fa899d3526fa629896940baddd9588b2a662",
    "43e1ef51ad69a9ee3c4aa9d00e01582858a96b15c57b4c89fe1568e743eed147",
    "8dddccb71e80288c5dfea6ee1f1c3136d1455c765534eab541e601345835d776",
    "d60b7e71d7947598af2a4b4c8d1ac267e079e14bc227e26a5f5736319d37afac",
    "ec17285a8c64d1c52e40e2f6bf40c5e42c7f288fd3eeff5f98c8e963281b48d0",
    "a353828bfe329c3d050bd80c3956645efe1aaa7b85696a41f564004f9e9263c6",
}

# Known, accepted uses: (path, fingerprint, why).
ALLOWED = {
    # The cloud address the engine calls. Shipped binaries contact it, so it is public in
    # practice; replace it with a public alias, then remove this entry.
    ("branding.yaml", "43e1ef51ad69a9ee3c4aa9d00e01582858a96b15c57b4c89fe1568e743eed147", "cloud_url"),
}
allowed = {(path, fp) for path, fp, _why in ALLOWED}

# The release tooling has to spell the names out to remove them. This folder is itself
# removed from every public commit, so nothing in it is published.
EXEMPT_DIR = "internal/oss/"

MAX_PARTS = 4
WORD = re.compile(r"[A-Za-z0-9_-]+")
CAMEL = re.compile(r"(?<=[a-z0-9])(?=[A-Z])")


def fingerprint(text):
    return hashlib.sha256(text.encode()).hexdigest()


def candidates(word):
    """Every run of up to MAX_PARTS parts of a word, joined and lowercased."""
    parts = [p.lower() for p in re.split(r"[-_]+", CAMEL.sub("-", word)) if p]
    for i in range(len(parts)):
        for j in range(i + 1, min(i + MAX_PARTS, len(parts)) + 1):
            yield "".join(parts[i:j])


def hits(text):
    for word in WORD.findall(text):
        for c in candidates(word):
            fp = fingerprint(c)
            if fp in PRIVATE:
                yield word, fp


def tracked_files():
    out = subprocess.run(["git", "ls-files", "-z"], check=True, capture_output=True).stdout
    return [p for p in out.decode().split("\0") if p]


def main(paths):
    found = 0
    paths = [p for p in paths if not p.startswith(EXEMPT_DIR)]
    for path in paths:
        for word, fp in hits(path):
            if (path, fp) not in allowed:
                print(f"{path}: the path names a private project ({word})")
                found += 1
        try:
            with open(path, "rb") as f:
                data = f.read()
        except (IsADirectoryError, FileNotFoundError):
            continue  # a submodule, or a file deleted but not yet committed
        if b"\0" in data[:8192]:
            continue  # binary
        for n, line in enumerate(data.decode("utf-8", "replace").splitlines(), 1):
            for word, fp in hits(line):
                if (path, fp) not in allowed:
                    print(f"{path}:{n}: names a private project ({word})")
                    found += 1
    if found:
        print(f"{found} mention(s) of private projects. Use the public concept instead "
              "(for example \"Tomosu cloud\"), or move the file out of this repository.")
        return 1
    print(f"No private project names in {len(paths)} files.")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:] or tracked_files()))
