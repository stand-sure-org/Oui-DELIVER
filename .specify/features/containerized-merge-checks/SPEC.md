# Feature Specification: Containerized Merge Checks & OCI Attestation Short-Circuiting

**Feature ID**: `containerized-merge-checks`
**Status**: Draft / Prototype Ready
**Date**: 2026-12-15
**Repository**: `stand-sure-org/Oui-DELIVER`

---

## 1. Problem Statement

Today, `Oui-DELIVER`'s reusable merge-check workflows (`merge-checks-generic.yml`, `merge-checks-node-v2.yml`, `merge-checks-python-uv.yml`, `merge-checks-go.yml`, `merge-checks-elixir.yml`, `merge-checks-angular.yml`) run exclusively on GitHub Actions and install check tooling dynamically on each run (`npx --yes`, `go install ...@latest`, `uv run --with`, third-party actions).

This creates four compounding issues:
1. **Slow feedback loop**: Developers and coding agents wait for push + GitHub runner cold-start + tool installation to learn about lint, secret, SAST, or dependency failures.
2. **Local/CI drift**: Running checks locally requires matching host tool versions, and `.github/actions/detect-changes` only runs in GitHub Actions (and has already drifted from newer lockfiles such as `uv.lock` and `bun.lock`).
3. **Redundant execution across commits and machines**: Re-running identical checks after docs-only edits, rebases, commit-message amends, or handoffs between machines wastes minutes and wall-clock time.
4. **Historical container-caching pain**: Naive CI container caching (uploading/downloading giant `node_modules`/`.venv` tarballs or bind-mounting macOS host dependency directories into Linux containers) is slow, fragile, and breaks on native binary mismatches (Mach-O vs ELF).

---

## 2. Goals & Non-Goals

### Goals
1. **Version-pinned check images**: Package shared check tools (`gitleaks`, `semgrep`, `shellcheck`, and later per-stack ecosystems) into small, digest-pinned OCI images published to GHCR (`ghcr.io/stand-sure-org/oui-checks-*`).
2. **Clean local execution at exact commit SHAs**: Run checks locally against a detached `git worktree` at a target commit SHA so checks inspect the exact committed tree without disturbing the developer's working tree or IDE state.
3. **Painless local caching**: Keep package/compiler caches and unpacked Linux dependency environments in **container-native named volumes** (never host macOS bind-mounted `node_modules`/`.venv`), and support multiple local runtimes (`docker`/OrbStack, Apple `container`, `podman`).
4. **Content-addressed input hashing**: Compute a deterministic per-check `input_hash` from `(check_name, pinned_image_digest, relevant_git_tree_blobs, check_config, optional_time_bucket)` using one shared implementation locally and in CI.
5. **Trusted attestation storage & short-circuiting**: Record cryptographically signed check attestations (`oui-check.attestation/v1`) as OCI artifacts in GHCR via `oras` (with local filesystem store fallback for offline/testing) so subsequent runs — on the same machine, other fleet machines, or PR CI — can verify and short-circuit unchanged checks in seconds.
6. **Strict SLSA boundary on tagged releases**: Public packages and tagged releases MUST never short-circuit from local attestations; they always run hermetic GitHub-hosted builds and SLSA Level 3 provenance (`generate-provenance.yaml`).

### Non-Goals (Phase 1)
- Modifying existing `.github/workflows/*` or `.github/actions/*` in `Oui-DELIVER` before the containerized runner and attestation flow are proven end-to-end.
- Replacing GitHub-hosted SLSA L3 release pipelines with self-hosted builds.
- Supporting untrusted external open-source PR contributors submitting local attestations (external PRs always fall back to CI execution).

---

## 3. Threat Model & Trust Boundaries

| Context | Actors | Trust Policy |
|---|---|---|
| **Local dev / fleet machines** (`standsure`, additional macOS/Linux agent hosts) | Owner + AI coding agents (Antigravity, Claude Code) | Fleet machines are trusted to produce PR-level attestations **when signed by a dedicated machine key** in `allowed_signers`. Keep the private signing key outside agent-writable paths (e.g., `/etc/oui-check/` owned by root or held by a pinned local runner/daemon) so an agent shell cannot forge passing attestations. |
| **Pull Request CI (same-org / trusted branch)** | GitHub Actions | Verifies signature against pinned `allowed_signers`, verifies `image_digest` matches the workflow's pinned digest, verifies `input_hash` matches the PR head tree, and checks TTL (for time-sensitive checks). Short-circuits on valid hit; runs the same container on miss and publishes the attestation back to GHCR. |
| **Tagged Releases / Public Packages** | GitHub Actions (`ubuntu-latest`) | **Hard SLSA L3 boundary.** Short-circuiting is forcibly disabled (`--no-short-circuit` / `GITHUB_REF_TYPE=tag`). Full hermetic build, security/license checks, and `slsa-github-generator` / `actions/attest-build-provenance` always execute on GitHub-hosted runners. |
| **Check Tool Images (`oui-checks-*`)** | GitHub Actions (`Oui-DELIVER`) | Built, pushed to GHCR, and attested with SLSA provenance from `Oui-DELIVER` CI. Consumed by immutable `@sha256:...` digest. |

---

## 4. Architecture

### 4.1 Single Binary, Dual Role (`oui-check`)

A single static Go binary (`checks/cmd/oui-check`) serves both host orchestration and in-container / CI verification:

- **Host orchestrator (`oui-check run`)**:
  1. Resolves target ref to an exact 40-char commit SHA (`git rev-parse --verify`).
  2. Computes per-check `input_hash` directly from git object hashes (`git ls-tree`) — zero working-tree mutation.
  3. Checks local cache / GHCR OCI store for a valid signed attestation; skips execution on hit unless `--force`.
  4. On miss, creates a detached worktree (`git worktree add --detach <tmp> <sha>`) with guaranteed cleanup on exit/signal.
  5. Invokes the pinned check image via the selected container runtime (`docker`/OrbStack, Apple `container`, or `podman`), mounting:
     - Worktree at the **same path** inside the container (read-only where possible) **plus** the repo's `.git` common dir at its exact host path so worktree `.git` pointers resolve cleanly for `gitleaks git` and `git` commands inside the container.
     - Persistent Linux-native named cache volumes per ecosystem (`oui-check-cache-go`, `oui-check-cache-uv`, `oui-check-cache-npm`, etc.).
  6. On exit `0`, builds an `oui-check.attestation/v1` JSON payload, signs it via OpenSSH `ssh-keygen -Y sign` (namespace `oui-check.v1`), and pushes it to GHCR via `oras` (or local store).

- **Hasher (`oui-check hash`)**:
  - Deterministic, pure-git computation of per-check `input_hash` and change categories (fixing gaps like missing `uv.lock` / `bun.lock`).
  - Identical output locally and in GitHub Actions.

- **Verifier (`oui-check verify`)**:
  - Fetches attestation from GHCR (`oras`) or local store by `<repo>-<check>-<input_hash[:32]>`.
  - Enforces:
    1. Not a tagged release / SLSA-enforced context.
    2. Valid OpenSSH signature (`ssh-keygen -Y verify`) from a principal listed in `allowed_signers`.
    3. Exact match on `repo`, `check`, `input_hash`, and `image_digest`.
    4. `status == "pass"` and attestation age within check TTL.
  - Exits `0` on verified hit (short-circuit allowed), non-zero on miss/invalid/expired.

- **In-container executor (`oui-check exec <check>`)**:
  - Standard entrypoint inside `oui-checks-*` images (`shellcheck`, `gitleaks`, `semgrep`, extensible to `node`, `python`, `go`).
  - Handles `git config --global --add safe.directory` cleanly and normalizes exit codes and JSON summaries.

### 4.2 Content-Addressed Input Hashing

Each check hashes only the inputs that actually affect its result:

| Check | Input Scope | Time Bucket / TTL |
|---|---|---|
| `shellcheck` | All `*.sh` files + `.shellcheckrc` (git blob OIDs) | None (indefinite for same image digest) |
| `gitleaks` | Commit SHA (`HEAD`) + `.gitleaks.toml` / `.gitleaksignore` | None (keyed to commit SHA) |
| `semgrep` | Non-doc source & config blobs + `.semgrep*` configs | None (indefinite for same image digest) |
| `licenses` | Ecosystem lockfiles + license allowlist configs | None |
| `vulnerabilities` | Ecosystem lockfiles + audit configs (`audit-ci.jsonc`, etc.) | **Daily UTC bucket (`YYYY-MM-DD`)**, max age 24h |
| `outdated` | Ecosystem manifests/lockfiles + ignore configs | **Daily UTC bucket (`YYYY-MM-DD`)**, max age 24h |
| `build-and-test` / `lint` | Source + lockfile + toolchain configs | None |

Input hash formula:
```text
sha256(
  "oui-check-input/v1\n"
  + "check=" + check_name + "\n"
  + "image=" + image_digest + "\n"
  + "bucket=" + time_bucket + "\n"
  + "config=" + canonical_config_json + "\n"
  + sorted("blob " + mode + " " + oid + " " + path + "\n")
)
```

### 4.3 OCI Attestation Storage (GHCR)

- **Repository**: Single shared org package `ghcr.io/<org>/oui-check-attestations` (configurable via `--store oci://ghcr.io/...`).
- **Tag format**: `<repo_slug>-<check>-<input_hash[:32]>` (always <= 128 chars, valid OCI tag `[a-z0-9._-]`).
- **Artifact media type**: `application/vnd.standsure.oui-check.attestation.v1+json`.
- **Payload**: Canonical JSON containing attestation fields + embedded armored `sshsig` signature (`signature` + `signer_principal`).
- **Lookup**: `oras pull` / manifest probe by exact tag — O(1), no registry listing required.
- **Retention**: Scheduled weekly GitHub Actions GC workflow prunes attestation package versions older than 30 days.

### 4.4 Local Machine & GitHub Setup

Local machines need only:
1. A container runtime: **OrbStack (`docker`)** (default on macOS), **Apple `container` CLI**, or **Podman** (auto-detected, override via `--runtime`).
2. `git`, `ssh-keygen` (built into macOS/Linux), and `oras` (for GHCR push/pull; optional when using local `--store file://...`).
3. **GHCR auth** (for pushing/reading private org attestations):
   - Either `gh auth refresh -s write:packages` + `gh auth token | oras login ghcr.io -u <user> --password-stdin`, or a fine-grained PAT / GitHub App installation token with `packages:write` scoped only to `oui-check-attestations`.
4. **Machine signing key**:
   - Generated once per machine via `oui-check keygen` (Ed25519).
   - Public key added to `allowed_signers` in `Oui-DELIVER`.
   - Private key stored outside agent-writable directories (recommended: `/etc/oui-check/signing_key` owned by `root`, invoked through a pinned wrapper/sudoers or `phlegyas` rule; fallback `~/.config/oui-check/signing_key` `0600` during solo prototyping).

---

## 5. Acceptance Criteria

1. `oui-check hash` produces deterministic, identical input hashes across repeated invocations and changes hash **only** when a check's relevant files, config, image digest, or TTL bucket changes (e.g., editing `README.md` does not change `shellcheck` or `semgrep` hashes).
2. `oui-check run` executes against a detached `git worktree` at an arbitrary commit SHA without modifying the caller's working tree, and cleans up the worktree even on failure.
3. Containerized `gitleaks` succeeds inside a detached worktree mount (verifying the `.git` common-dir mount design).
4. `oui-check` signs attestations with `ssh-keygen -Y sign` and `oui-check verify` accepts valid signatures while rejecting tampered payloads, untrusted signers, mismatched image digests, expired TTLs, and SLSA/tag-release contexts.
5. `oui-check-generic` Docker image builds cleanly on Apple Silicon (`arm64`) and Linux (`amd64`), runs `shellcheck` and `gitleaks` end-to-end against `Oui-DELIVER`, stores a signed attestation, and short-circuits on the second run.
6. Zero existing `.github/workflows/*` or `.github/actions/*` files are modified in Phase 1.
