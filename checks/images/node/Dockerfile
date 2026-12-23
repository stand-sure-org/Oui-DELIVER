# syntax=docker/dockerfile:1.7
#
# Node/Bun merge-check image for Oui-DELIVER (node-audit, node-outdated,
# gitleaks). Pre-installs audit-ci, npm-check-updates, and bun so checks run
# with zero cold npx downloads and cache into Linux-native named volumes.
#
# Build from checks/:
#   docker build -f images/node/Dockerfile -t oui-check-node:local .

FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS oui-builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/oui-check ./cmd/oui-check

FROM ghcr.io/gitleaks/gitleaks:v8.30.1 AS gitleaks-bin
FROM ghcr.io/oras-project/oras:v1.2.3 AS oras-bin
FROM oven/bun:1-slim AS bun-bin

FROM node:22-bookworm-slim AS node-checks
RUN apt-get update && apt-get install -y --no-install-recommends \
      git openssh-client ca-certificates libatomic1 \
    && rm -rf /var/lib/apt/lists/* \
    && git config --system --add safe.directory '*' \
    && npm install -g audit-ci@8.0.0 npm-check-updates@23.1.1 \
    && npm cache clean --force \
    && mkdir -p /cache/npm /cache/bun /cache/node-work

COPY --from=oui-builder /out/oui-check /usr/local/bin/oui-check
COPY --from=gitleaks-bin /usr/bin/gitleaks /usr/local/bin/gitleaks
COPY --from=oras-bin /bin/oras /usr/local/bin/oras
COPY --from=bun-bin /usr/local/bin/bun /usr/local/bin/bun

ENV NPM_CONFIG_CACHE=/cache/npm \
    BUN_INSTALL_CACHE_DIR=/cache/bun

LABEL org.opencontainers.image.source="https://github.com/stand-sure-org/Oui-DELIVER"
LABEL org.opencontainers.image.description="Oui-DELIVER containerized Node/Bun merge checks (audit-ci, npm-check-updates, bun audit, gitleaks)"
ENTRYPOINT ["oui-check"]
CMD ["help"]
