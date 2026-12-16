# Tasks: Containerized Merge Checks (Phase 1)

**Feature ID**: `containerized-merge-checks`

## Spec & Planning
- [x] Author `SPEC.md`, `PLAN.md`, and `TASKS.md` under `.specify/features/containerized-merge-checks/`

## Core Go Implementation (`checks/`)
- [x] Initialize `checks/go.mod` (stdlib-only)
- [x] Implement `internal/hasher`: git tree inspection, file categorization (`uv.lock`/`bun.lock` included), per-check deterministic `input_hash` + UTC day bucket for time-sensitive checks
- [x] Implement `internal/worktree`: detached worktree creation, `.git` common-dir resolution, guaranteed cleanup
- [x] Implement `internal/attest`: `oui-check.attestation/v1` envelope, canonical signing payload, `ssh-keygen -Y sign`/`verify`, TTL & SLSA-tag guardrails
- [x] Implement `internal/store`: `Store` interface, `FileStore` (`file://`), and `OCIStore` (`oci://` via `oras`)
- [x] Implement `internal/runtime`: `docker` (OrbStack), Apple `container`, and `podman` runtime drivers with dual-path git worktree mount & Linux named cache volumes
- [x] Implement `internal/executor`: in-container check runners (`shellcheck`, `gitleaks`, `semgrep`)
- [x] Implement `cmd/oui-check`: `hash`, `run`, `verify`, `exec`, `keygen`, `doctor` subcommands

## Tests
- [x] Unit & integration tests for `hasher` (real temp git repo, docs-only invariance, lockfile sensitivity, TTL bucket)
- [x] Unit tests for `worktree` (detached checkout, `.git` common dir, cleanup)
- [x] Unit tests for `attest` (real `ssh-keygen` Ed25519 sign/verify, tamper detection, wrong signer, digest mismatch, TTL expiry, SLSA tag refusal)
- [x] Unit tests for `store` (`FileStore` round-trip, OCI tag normalization/length limits)
- [x] Unit tests for `runtime` (argument generation for `docker`, Apple `container`, `podman`, dual git mounts, cache volumes)

## Container Image & Docs
- [x] Create `checks/images/generic/Dockerfile` (`oui-check` + `gitleaks` + `shellcheck` + `semgrep` + `git` + `openssh-client`)
- [x] Create `checks/Makefile` and `checks/README.md` (local setup, GHCR auth, signing key isolation, multi-machine workflow)

## End-to-End Local Verification
- [x] Run `go test -race ./...`
- [x] Build `oui-check-generic:local` via Docker/OrbStack
- [x] Run `oui-check run` against `Oui-DELIVER` HEAD (`shellcheck` + `gitleaks`) in a real detached worktree
- [x] Confirm signed attestation creation, cache-hit short-circuit on second run, and SLSA tag refusal
- [x] Confirm `git status` shows zero changes to existing `.github/actions/*` or `.github/workflows/*`
