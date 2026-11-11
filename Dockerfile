# Engine image. Built from source; the binary embeds a signed rules snapshot.
FROM golang:1.24-bookworm AS build
WORKDIR /src
COPY . .
RUN make deps snapshot

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /data engine && mkdir -p /data && chown engine /data
COPY --from=build /src/bin/tomosu /usr/local/bin/tomosu
USER engine
VOLUME /data
# OTLP/gRPC, OTLP/HTTP, local UI
EXPOSE 4317 4318 7600
ENTRYPOINT ["tomosu"]
CMD ["run", "--listen", "0.0.0.0", "--ui", "0.0.0.0:7600", "--data-dir", "/data"]
