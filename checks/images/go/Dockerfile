# syntax=docker/dockerfile:1.7
#
# Go merge-check image for Oui-DELIVER (go-test, go-lint, govulncheck, gofmt,
# gitleaks, shellcheck). Uses Debian bookworm so `go test -race` works natively
# on both linux/amd64 and linux/arm64.
#
# Build from checks/:
#   docker build -f images/go/Dockerfile -t oui-check-go:local .

# Both stages use Go 1.26 for version alignment. The runtime stage uses Debian
# bookworm (glibc) because `go test -race` requires glibc on linux/amd64 and
# linux/arm64 (musl/Alpine does not support the Go race detector).
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS oui-builder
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
FROM golangci/golangci-lint:v2.1.6 AS golangci-bin

FROM golang:1.26-bookworm AS go-checks
RUN apt-get update && apt-get install -y --no-install-recommends \
      git openssh-client ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && git config --system --add safe.directory '*' \
    && go install golang.org/x/vuln/cmd/govulncheck@v1.11.0 \
    && mkdir -p /cache/go/mod /cache/go/build /cache/golangci-lint

COPY --from=oui-builder /out/oui-check /usr/local/bin/oui-check
COPY --from=gitleaks-bin /usr/bin/gitleaks /usr/local/bin/gitleaks
COPY --from=shellcheck-bin /bin/shellcheck /usr/local/bin/shellcheck
COPY --from=oras-bin /bin/oras /usr/local/bin/oras
COPY --from=golangci-bin /usr/bin/golangci-lint /usr/local/bin/golangci-lint

ENV GOMODCACHE=/cache/go/mod \
    GOCACHE=/cache/go/build \
    GOLANGCI_LINT_CACHE=/cache/golangci-lint \
    GOTOOLCHAIN=auto

LABEL org.opencontainers.image.source="https://github.com/stand-sure-org/Oui-DELIVER"
LABEL org.opencontainers.image.description="Oui-DELIVER containerized Go merge checks (go-test, go-lint, govulncheck, gofmt, gitleaks, shellcheck)"
ENTRYPOINT ["oui-check"]
CMD ["help"]
