# syntax=docker/dockerfile:1.7
#
# Multi-target check image for Oui-DELIVER generic merge checks.
#
# Targets:
#   - lite    (~50 MB): oui-check + gitleaks + shellcheck + oras + git + openssh-client
#   - generic (full):   adds semgrep for full SAST + secrets + shellcheck parity
#
# Build from checks/ directory:
#   docker build -f images/generic/Dockerfile --target lite    -t oui-check-generic:local .
#   docker build -f images/generic/Dockerfile --target generic -t oui-check-generic:full  .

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
FROM koalaman/shellcheck:v0.10.0 AS shellcheck-bin
FROM ghcr.io/oras-project/oras:v1.2.3 AS oras-bin

# Lightweight target: gitleaks + shellcheck + oui-check + oras + openssh-client
FROM alpine:3.21 AS lite
# safe.directory '*': this is a single-purpose CI image, not a multi-user host.
# Job containers and the beelink signer run as root on a workspace owned by
# another user, which git would otherwise refuse as dubious ownership.
RUN apk add --no-cache git openssh-client bash ca-certificates \
    && git config --system --add safe.directory '*' \
    && mkdir -p /etc/oui-check
COPY --from=oui-builder /out/oui-check /usr/local/bin/oui-check
COPY --from=gitleaks-bin /usr/bin/gitleaks /usr/local/bin/gitleaks
COPY --from=shellcheck-bin /bin/shellcheck /usr/local/bin/shellcheck
COPY --from=oras-bin /bin/oras /usr/local/bin/oras
COPY allowed_signers /etc/oui-check/allowed_signers
LABEL org.opencontainers.image.source="https://github.com/stand-sure-org/Oui-DELIVER"
LABEL org.opencontainers.image.description="Oui-DELIVER containerized merge checks (lite: gitleaks, shellcheck, attestations)"
ENTRYPOINT ["oui-check"]
CMD ["help"]

# Full generic target: layers oui-check, gitleaks, shellcheck, oras onto semgrep
FROM semgrep/semgrep:1.102.0 AS generic
USER root
RUN set -eu; \
    if command -v apk >/dev/null 2>&1; then \
      apk add --no-cache git openssh-client bash ca-certificates; \
    elif command -v apt-get >/dev/null 2>&1; then \
      apt-get update && apt-get install -y --no-install-recommends git openssh-client bash ca-certificates && rm -rf /var/lib/apt/lists/*; \
    else \
      echo "Unsupported package manager in semgrep base image" >&2; exit 1; \
    fi; \
    mkdir -p /etc/oui-check
COPY --from=oui-builder /out/oui-check /usr/local/bin/oui-check
COPY --from=gitleaks-bin /usr/bin/gitleaks /usr/local/bin/gitleaks
COPY --from=shellcheck-bin /bin/shellcheck /usr/local/bin/shellcheck
COPY --from=oras-bin /bin/oras /usr/local/bin/oras
COPY allowed_signers /etc/oui-check/allowed_signers
LABEL org.opencontainers.image.source="https://github.com/stand-sure-org/Oui-DELIVER"
LABEL org.opencontainers.image.description="Oui-DELIVER containerized merge checks (generic: semgrep, gitleaks, shellcheck)"
ENTRYPOINT ["oui-check"]
CMD ["help"]
