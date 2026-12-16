package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2EContainerizedChecks exercises the full local workflow against the live
// container runtime (OrbStack/Docker):
//   1. keygen + allowed_signers
//   2. cold run of gitleaks + shellcheck in a detached git worktree
//   3. warm re-run proving signed attestation short-circuit ([CACHED])
//   4. verify gate accepting branch ref and refusing tag ref (SLSA guardrail)
//
// Run with: OUI_CHECK_E2E=1 go test -v ./cmd/oui-check
func TestE2EContainerizedChecks(t *testing.T) {
	if os.Getenv("OUI_CHECK_E2E") != "1" {
		t.Skip("set OUI_CHECK_E2E=1 to run end-to-end container checks")
	}

	image := os.Getenv("OUI_CHECK_E2E_IMAGE")
	if image == "" {
		image = "oui-check-generic:local"
	}

	tmp := t.TempDir()
	bin := filepath.Join(tmp, "oui-check")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build oui-check: %v\n%s", err, string(out))
	}

	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	keyPath := filepath.Join(tmp, "signing_key")
	keygenOut := runCLI(t, bin, "keygen", "--out", keyPath, "--principal", "e2e-host")

	var allowedLine string
	for _, line := range strings.Split(keygenOut, "\n") {
		if strings.Contains(line, `namespaces="oui-check.v1"`) {
			allowedLine = strings.TrimSpace(line)
			break
		}
	}
	if allowedLine == "" {
		t.Fatalf("could not find allowed_signers line in keygen output:\n%s", keygenOut)
	}
	allowedPath := filepath.Join(tmp, "allowed_signers")
	if err := os.WriteFile(allowedPath, []byte(allowedLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	storeURI := "file://" + filepath.Join(tmp, "store")

	// 1. Cold run: executes inside container against detached worktree and signs attestations.
	coldOut := runCLI(t, bin, "run",
		"--repo", repo,
		"--ref", "HEAD",
		"--checks", "gitleaks,shellcheck",
		"--shellcheck-severity", "error",
		"--image", image,
		"--store", storeURI,
		"--signing-key", keyPath,
		"--principal", "e2e-host",
		"--allowed-signers", allowedPath,
	)
	t.Logf("cold run:\n%s", coldOut)
	if !strings.Contains(coldOut, "[PASS]   gitleaks") || !strings.Contains(coldOut, "[ATTEST] gitleaks") {
		t.Fatalf("expected gitleaks PASS and ATTEST in cold run:\n%s", coldOut)
	}
	if !strings.Contains(coldOut, "[PASS]   shellcheck") || !strings.Contains(coldOut, "[ATTEST] shellcheck") {
		t.Fatalf("expected shellcheck PASS and ATTEST in cold run:\n%s", coldOut)
	}

	// 2. Warm run: must short-circuit both checks with zero container invocations.
	warmOut := runCLI(t, bin, "run",
		"--repo", repo,
		"--ref", "HEAD",
		"--checks", "gitleaks,shellcheck",
		"--shellcheck-severity", "error",
		"--image", image,
		"--store", storeURI,
		"--allowed-signers", allowedPath,
	)
	t.Logf("warm run:\n%s", warmOut)
	if !strings.Contains(warmOut, "[CACHED] gitleaks") || !strings.Contains(warmOut, "[CACHED] shellcheck") {
		t.Fatalf("expected both checks to hit attestation cache:\n%s", warmOut)
	}
	if strings.Contains(warmOut, "[RUN]") {
		t.Fatalf("warm run should not execute containers:\n%s", warmOut)
	}

	// 3. Verify gate: branch succeeds, tag refuses (SLSA boundary).
	digestOut, err := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", image).Output()
	if err != nil {
		t.Fatalf("inspect image digest: %v", err)
	}
	imgDigest := strings.TrimSpace(string(digestOut))

	verifyOut := runCLI(t, bin, "verify",
		"--repo", repo,
		"--ref", "HEAD",
		"--check", "gitleaks",
		"--image-digest", imgDigest,
		"--store", storeURI,
		"--allowed-signers", allowedPath,
		"--github-output",
	)
	t.Logf("verify (branch):\n%s", verifyOut)
	if !strings.Contains(verifyOut, "cached=true") {
		t.Fatalf("expected cached=true on branch verify:\n%s", verifyOut)
	}

	tagCmd := exec.Command(bin, "verify",
		"--repo", repo,
		"--ref", "HEAD",
		"--check", "gitleaks",
		"--image-digest", imgDigest,
		"--store", storeURI,
		"--allowed-signers", allowedPath,
		"--ref-type", "tag",
		"--github-output",
	)
	var tagBuf bytes.Buffer
	tagCmd.Stdout = &tagBuf
	tagCmd.Stderr = &tagBuf
	if err := tagCmd.Run(); err == nil {
		t.Fatalf("expected tag verify to fail under SLSA guardrail, but it succeeded:\n%s", tagBuf.String())
	}
	t.Logf("verify (tag refused as expected):\n%s", tagBuf.String())
	if !strings.Contains(tagBuf.String(), "cached=false") {
		t.Fatalf("expected cached=false on tag refusal:\n%s", tagBuf.String())
	}
}

func runCLI(t *testing.T, bin string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", bin, args, err, string(out))
	}
	return string(out)
}
