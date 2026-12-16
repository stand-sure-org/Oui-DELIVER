# Implementation Plan: Containerized Merge Checks

**Feature ID**: `containerized-merge-checks`
**Spec**: [SPEC.md](./SPEC.md)

---

## Phase 1: Core Runner, Generic Image & Local End-to-End Proof (This Build-Out)

Strictly additive under `checks/` and `.specify/` — zero edits to existing `.github/workflows/*` or `.github/actions/*`.

### 1.1 Go Module & Core Packages (`checks/`)
- `checks/go.mod` — Go module `github.com/stand-sure-org/Oui-DELIVER/checks` (stdlib-only, zero third-party Go dependencies for fast, auditable builds).
- `checks/internal/hasher/` — Git tree inspection (`git ls-tree -r`, `git rev-parse`) and per-check deterministic `input_hash` computation + change categorization (`deps_changed`, `source_changed`, `config_changed`, `docs_only`, including `uv.lock` and `bun.lock`).
- `checks/internal/worktree/` — Detached `git worktree` lifecycle (`Create`, `Cleanup`, resolving `GitCommonDir` for container mounts).
- `checks/internal/attest/` — `oui-check.attestation/v1` schema, canonical JSON serialization, OpenSSH `sshsig` signing (`ssh-keygen -Y sign`), verification (`ssh-keygen -Y verify`), TTL & image-digest & SLSA-tag guardrails.
- `checks/internal/store/` — Pluggable attestation store interface:
  - `FileStore` (`file:///path/to/dir`) for offline local cache & unit/integration testing.
  - `OCIStore` (`oci://ghcr.io/<org>/oui-check-attestations`) shelling out to `oras` (`oras push`, `oras pull`, `oras manifest fetch`) with deterministic tags `<repo>-<check>-<hash[:32]>`.
- `checks/internal/runtime/` — Container runtime abstraction supporting:
  - `docker` (OrbStack / Docker Desktop / Linux Docker Engine)
  - `container` (Apple native `container` CLI)
  - `podman`
  - Auto-detection + explicit `--runtime` override, dual-path mount (`worktree` + `.git` common dir), and named Linux cache volumes.
- `checks/internal/executor/` — In-container check runners (`shellcheck`, `gitleaks`, `semgrep`) used by `oui-check exec`.

### 1.2 CLI Entrypoint (`checks/cmd/oui-check`)
Subcommands:
- `oui-check hash` — Print per-check input hashes & change categories (JSON or GitHub Actions `$GITHUB_OUTPUT` format).
- `oui-check run` — Orchestrate worktree + cache check + container run + sign + store.
- `oui-check verify` — Verify an attestation in local/OCI store (used by CI short-circuit gate).
- `oui-check exec` — Run a check directly inside the check container.
- `oui-check keygen` — Generate an Ed25519 machine signing key + `allowed_signers` line.
- `oui-check doctor` — Inspect local runtime (`docker`/`container`/`podman`), `oras`, `gh`, `ssh-keygen`, and GHCR auth scopes.

### 1.3 Generic Check Image (`checks/images/generic/Dockerfile`)
- Multi-stage Dockerfile building static Linux `oui-check` binary + pinning `gitleaks`, `shellcheck`, `semgrep`, `git`, `openssh-client`, `oras`.
- Includes `checks/Makefile` and `checks/README.md` with setup instructions for macOS (OrbStack / Apple `container`), Linux fleet machines, and GitHub Actions.

### 1.4 Verification
- `go test -race ./...` covering hasher determinism, docs-only cache stability, worktree creation/cleanup, SSH signature sign/verify/tamper/untrusted/TTL/SLSA-tag rejection, FileStore round-trips, and runtime command construction.
- Build `oui-check-generic:local` via Docker/OrbStack and run `oui-check run` end-to-end against `Oui-DELIVER` at `HEAD`, proving:
  1. Detached worktree + `.git` common-dir mount works for `gitleaks` and `shellcheck`.
  2. Signed attestation is written to store.
  3. Immediate re-run short-circuits via verified attestation.
  4. `oui-check verify --ref-type tag` refuses to short-circuit (SLSA guardrail).

---

## Phase 2: Publish Images & Opt-In CI Integration (Follow-Up PR)
- Add `.github/workflows/build-check-images.yml` to build multi-arch (`amd64`/`arm64`) `oui-checks-generic` with SLSA L3 provenance and push to GHCR.
- Add scheduled GC workflow for `oui-check-attestations` versions older than 30 days.
- Add `checks/allowed_signers` with fleet public keys.
- Wire `merge-checks-generic.yml` behind an opt-in input (`use_container_checks: true`) to verify GHCR attestations and short-circuit on hit.

## Phase 3: Stack Images & Fleet Scale-Out (Follow-Up)
- Add `oui-checks-node`, `oui-checks-python-uv`, `oui-checks-go` images with named Linux cache volumes (`UV_CACHE_DIR`, `GOMODCACHE`, `GOCACHE`, `npm`/`bun` store).
- Add pre-push hook integration via `repo-guardian` and optional root-owned/daemon signing wrapper for AI agent isolation across fleet machines.
