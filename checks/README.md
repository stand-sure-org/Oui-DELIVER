# `oui-check` — Containerized Merge Checks & OCI Attestation Short-Circuiting

Spec & architecture: [.specify/features/containerized-merge-checks/SPEC.md](../.specify/features/containerized-merge-checks/SPEC.md)

`oui-check` runs shared `Oui-DELIVER` merge checks locally in pinned OCI containers against a **detached `git worktree`** at an exact commit SHA, signs passing results with OpenSSH (`ssh-keygen -Y sign`), and stores attestations in **GHCR (OCI 1.1 via `oras`)** or a local filesystem cache so subsequent runs and PR CI can short-circuit when relevant inputs haven't changed.

> **SLSA Release Boundary**: Tagged releases (`GITHUB_REF_TYPE=tag` or `--require-slsa`) **always refuse** cached attestations and must execute GitHub-hosted builds, with SLSA provenance in public repos (`.github/workflows/generate-provenance.yaml`).

---

## Quick Start (Local)

### 1. Check your environment
```bash
cd checks
make build
./bin/oui-check doctor
```

Supported container runtimes (auto-detected, override with `--runtime`):
- **OrbStack / Docker** (`docker`) — default on macOS and Linux
- **Apple native `container` CLI** (`container`)
- **Podman** (`podman`)

### 2. Build the local generic check image
```bash
# Fast ~50MB image (gitleaks + shellcheck + oras + oui-check)
make image-lite

# Full generic image (adds semgrep)
make image-full
```

### 3. Generate a machine signing key
```bash
./bin/oui-check keygen --out ~/.config/oui-check/signing_key --principal "$(hostname -s)"
```
Paste the printed `allowed_signers` line into your `allowed_signers` file (for fleet/CI sharing, check the public keys into `Oui-DELIVER`).

> **Agent isolation tip**: On machines running coding agents (Antigravity, Claude Code), keep the private key in a root-owned path (e.g. `/etc/oui-check/signing_key`, `0600`) and invoke `oui-check run` via a pinned wrapper so an agent shell cannot mint forged attestations.

### 4. Run checks against a detached worktree
```bash
# Offline / local file store
./bin/oui-check run \
  --repo .. \
  --ref HEAD \
  --checks shellcheck,gitleaks \
  --image oui-check-generic:local \
  --signing-key ~/.config/oui-check/signing_key \
  --allowed-signers ~/.config/oui-check/allowed_signers

# Re-running immediately short-circuits via the signed attestation:
./bin/oui-check run \
  --repo .. \
  --ref HEAD \
  --checks shellcheck,gitleaks \
  --image oui-check-generic:local \
  --allowed-signers ~/.config/oui-check/allowed_signers
```

---

## Using GHCR as the Shared Fleet Attestation Store

To share signed attestations across multiple machines and GitHub Actions PR runs:

1. **Authenticate `oras` to GHCR** (one-time per machine):
   ```bash
   # Ensure your gh token has write:packages (or use a fine-grained PAT)
   gh auth refresh -s write:packages
   gh auth token | oras login ghcr.io -u "$(gh api user -q .login)" --password-stdin
   ```
2. **Pass `--store oci://ghcr.io/stand-sure-org/oui-check-attestations`** to `oui-check run` and `oui-check verify`:
   ```bash
   ./bin/oui-check run \
     --repo .. \
     --ref HEAD \
     --checks shellcheck,gitleaks \
     --image oui-check-generic:local \
     --store oci://ghcr.io/stand-sure-org/oui-check-attestations \
     --signing-key ~/.config/oui-check/signing_key \
     --allowed-signers ~/.config/oui-check/allowed_signers
   ```
3. **CI verification gate** (in a PR workflow job — note that callers enabling `use_container_checks: true` must grant `permissions: { contents: read, packages: read }` so `verify-attestations` can pull the lightweight verifier image and read GHCR attestations):
   ```bash
   oui-check verify \
     --repo . \
     --ref "$GITHUB_SHA" \
     --check shellcheck \
     --image-digest "sha256:..." \
     --store oci://ghcr.io/stand-sure-org/oui-check-attestations \
     --allowed-signers ./allowed_signers \
     --github-output >> "$GITHUB_OUTPUT"
   ```

---

## Why Detached Worktrees + Named Cache Volumes?

1. **Exact commit fidelity**: Checking out `<sha>` into a temporary detached worktree guarantees uncommitted host changes never leak into check results, and your working tree / IDE stays untouched.
2. **Git inside containers**: `oui-check` mounts both the worktree and the repo's `.git` common directory read-only at their exact host paths, so the worktree's `.git` pointer resolves natively for `gitleaks git` and `git ls-files`.
3. **Zero Bitbucket cache pain**: Ecosystem caches (`oui-check-cache-go`, `oui-check-cache-uv`, `oui-check-cache-npm`, `oui-check-cache-semgrep`) live in **Linux-native named Docker volumes** rather than host macOS bind mounts or uploaded cache tarballs — avoiding both VirtioFS slowdowns and Mach-O/ELF binary mismatches.
