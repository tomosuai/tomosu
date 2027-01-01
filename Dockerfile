# syntax=docker/dockerfile:1
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

# Engine image. Built from source; the binary embeds a signed rules snapshot.
# A plain build signs it with a throwaway development key. Release builds
# (RELEASE=1) embed the community rules the release workflow already signed:
# pass the folder holding rules-community-<VERSION>.json and its .sig as the
# build context "rules" (docker build --build-context rules=<folder>). The bundle
# is checked against engine/internal/snapshot/release.pub.json; no key is needed.
# .git is not in the build context (.dockerignore): pass VERSION and COMMIT
# to stamp the binary, for example
#   docker build --build-arg VERSION="$(git describe --tags --always)" --build-arg COMMIT="$(git rev-parse --short HEAD)" .
# Empty unless a release build passes the "rules" build context.
FROM scratch AS rules

FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
ARG RELEASE=0
ARG VERSION=dev
ARG COMMIT=unknown
WORKDIR /src
# Modules first, so this layer is cached until go.mod or go.sum change.
COPY engine/go.mod engine/go.sum engine/
RUN cd engine && go mod download && go mod verify
COPY . .
RUN --mount=type=bind,from=rules,target=/rules \
    if [ "$RELEASE" = 1 ]; then \
      make snapshot-signed RELEASE_BUNDLE="/rules/rules-community-$VERSION.json" VERSION="$VERSION" COMMIT="$COMMIT"; \
    else \
      make snapshot VERSION="$VERSION" COMMIT="$COMMIT"; \
    fi \
 && make third-party-licenses

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c
# Upgrade first: the tag can lag Debian security fixes (the CI image scan fails on them).
RUN apt-get update && apt-get upgrade -y && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /data engine && mkdir -p /data && chown engine /data
COPY --from=build /src/bin/tomosu /usr/local/bin/tomosu
COPY --from=build /src/LICENSE /src/ADDITIONAL-TERMS.md /src/TRADEMARKS.md /src/NOTICE /src/dist/THIRD_PARTY_LICENSES /usr/share/doc/tomosu/
# The embedded community rules are Apache-2.0 (rules/LICENSE).
COPY --from=build /src/rules/LICENSE /usr/share/doc/tomosu/LICENSE-rules
USER engine
VOLUME /data
# OTLP/gRPC, OTLP/HTTP, local UI
EXPOSE 4317 4318 7600
ENTRYPOINT ["tomosu"]
CMD ["run", "--listen", "0.0.0.0", "--ui", "0.0.0.0:7600", "--data-dir", "/data"]
