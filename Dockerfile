# syntax=docker/dockerfile:1
FROM golang:1.26-bookworm AS builder
ARG VERSION=0.15.0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN mkdir -p /out/plugins/linux/amd64 && \
    CGO_ENABLED=1 go build -trimpath -buildvcs=false -buildmode=c-shared \
      -ldflags="-s -w -X main.pluginVersion=${VERSION}" \
      -o /out/plugins/linux/amd64/antigravity-acp-v${VERSION}.so ./cmd/plugin && \
    CGO_ENABLED=0 go build -trimpath -buildvcs=false \
      -ldflags="-s -w -X main.bridgeVersion=${VERSION}" -o /out/acp-bridge ./cmd/bridge && \
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -o /out/acp-healthcheck ./cmd/healthcheck

FROM eceasy/cli-proxy-api:v8.0.69 AS cpa
ARG VERSION=0.15.0
ARG REVISION=unknown
LABEL org.opencontainers.image.source="https://github.com/brucelau1987cn/cliproxy-antigravity-acp" \
      org.opencontainers.image.version="${VERSION}" org.opencontainers.image.revision="${REVISION}"
COPY --from=builder /out/plugins/ /opt/acp/plugins/

FROM debian:bookworm-slim AS bridge
ARG VERSION=0.15.0
ARG REVISION=unknown
LABEL org.opencontainers.image.source="https://github.com/brucelau1987cn/cliproxy-antigravity-acp" \
      org.opencontainers.image.version="${VERSION}" org.opencontainers.image.revision="${REVISION}"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && \
    apt-get clean && \
    groupadd --gid 10001 acp && useradd --uid 10001 --gid acp --home-dir /home/acp --create-home acp && \
    mkdir -p /work && chown acp:acp /work
COPY --from=builder /out/acp-bridge /out/acp-healthcheck /usr/local/bin/
# The proprietary official CLI is downloaded and checksum-verified on first boot;
# it is deliberately NOT redistributed as part of these container images.
ENV HOME=/home/acp WORK_ROOT=/work AGY_BINARY=/usr/local/bin/agy BRIDGE_TOKEN_FILE=/run/acp-token ACP_CLI_BOOTSTRAP=true
USER 10001:10001
WORKDIR /work
ENTRYPOINT ["/usr/local/bin/acp-bridge"]
