# syntax=docker/dockerfile:1.7
#
# Python (uv) merge-check image for Oui-DELIVER (python-audit, python-outdated,
# python-licenses, gitleaks). Uses UV_CACHE_DIR and UV_PROJECT_ENVIRONMENT on
# Linux-native named volumes so detached worktrees stay read-only.
#
# Build from checks/:
#   docker build -f images/python-uv/Dockerfile -t oui-check-python-uv:local .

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
FROM ghcr.io/astral-sh/uv:0.6.14 AS uv-bin

FROM python:3.12-slim AS python-uv-checks
RUN apt-get update && apt-get install -y --no-install-recommends \
      git openssh-client ca-certificates jq \
    && rm -rf /var/lib/apt/lists/* \
    && git config --system --add safe.directory '*' \
    && mkdir -p /cache/uv /cache/uv-venv

COPY --from=oui-builder /out/oui-check /usr/local/bin/oui-check
COPY --from=gitleaks-bin /usr/bin/gitleaks /usr/local/bin/gitleaks
COPY --from=oras-bin /bin/oras /usr/local/bin/oras
COPY --from=uv-bin /uv /uvx /usr/local/bin/

ENV UV_CACHE_DIR=/cache/uv \
    UV_LINK_MODE=copy

LABEL org.opencontainers.image.source="https://github.com/stand-sure-org/Oui-DELIVER"
LABEL org.opencontainers.image.description="Oui-DELIVER containerized Python/uv merge checks (pip-audit, pip-licenses, uv lock check, gitleaks)"
ENTRYPOINT ["oui-check"]
CMD ["help"]
