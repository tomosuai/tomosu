# syntax=docker/dockerfile:1
# Engine image. Built from source; the binary embeds a signed rules snapshot.
# A plain build signs it with a throwaway development key. Release builds
# (RELEASE=1) sign the community rules with the release key, passed as the
# build secret "rules_key" and never stored in the image.
FROM golang:1.24-bookworm AS build
ARG RELEASE=0
ARG VERSION=dev
WORKDIR /src
# Modules first, so this layer is cached until go.mod or go.sum change.
COPY engine/go.mod engine/go.sum engine/
RUN cd engine && go mod download && go mod verify
COPY . .
RUN --mount=type=secret,id=rules_key \
    if [ "$RELEASE" = 1 ]; then \
      make snapshot-release RELEASE_KEY=/run/secrets/rules_key VERSION="$VERSION"; \
    else \
      make snapshot; \
    fi \
 && make third-party-licenses

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /data engine && mkdir -p /data && chown engine /data
COPY --from=build /src/bin/tomosu /usr/local/bin/tomosu
COPY --from=build /src/LICENSE /src/NOTICE /src/dist/THIRD_PARTY_LICENSES /usr/share/doc/tomosu/
USER engine
VOLUME /data
# OTLP/gRPC, OTLP/HTTP, local UI
EXPOSE 4317 4318 7600
ENTRYPOINT ["tomosu"]
CMD ["run", "--listen", "0.0.0.0", "--ui", "0.0.0.0:7600", "--data-dir", "/data"]
