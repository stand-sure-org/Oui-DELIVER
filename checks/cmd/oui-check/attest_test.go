package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/attest"
)

const testImageDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

// attestFixture is a one-commit git repo plus a signing key and its
// allowed_signers file, all under t.TempDir().
type attestFixture struct {
	repo, sha, key, signers, store string
}

func newAttestFixture(t *testing.T) attestFixture {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not available")
	}
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "feature")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	git("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "run.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "fixture")
	sha := git("rev-parse", "HEAD")

	key := filepath.Join(tmp, "signing_key")
	_, line, err := attest.Keygen(context.Background(), key, "test@oui-check")
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	signers := filepath.Join(tmp, "allowed_signers")
	if err := os.WriteFile(signers, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return attestFixture{repo: repo, sha: sha, key: key, signers: signers, store: "file://" + filepath.Join(tmp, "store")}
}

func (f attestFixture) attestArgs(extra ...string) []string {
	args := []string{
		"--repo", f.repo,
		"--repo-slug", "acme/demo",
		"--expect-sha", f.sha,
		"--checks", "shellcheck",
		"--image-digest", testImageDigest,
		"--store", f.store,
		"--signing-key", f.key,
		"--principal", "test@oui-check",
		"--runner", "test/attest",
	}
	return append(args, extra...)
}

func (f attestFixture) verify() error {
	return cmdVerify(context.Background(), []string{
		"--repo", f.repo,
		"--repo-slug", "acme/demo",
		"--check", "shellcheck",
		"--image-digest", testImageDigest,
		"--store", f.store,
		"--allowed-signers", f.signers,
	})
}

func TestAttestThenVerifyRoundTrip(t *testing.T) {
	f := newAttestFixture(t)
	if err := cmdAttest(context.Background(), f.attestArgs()); err != nil {
		t.Fatalf("attest: %v", err)
	}
	if err := f.verify(); err != nil {
		t.Fatalf("verify after attest: %v", err)
	}
}

func TestAttestRefusesSHAMismatch(t *testing.T) {
	f := newAttestFixture(t)
	args := f.attestArgs()
	for i, a := range args {
		if a == f.sha {
			args[i] = strings.Repeat("0", 40)
		}
	}
	err := cmdAttest(context.Background(), args)
	if err == nil || !strings.Contains(err.Error(), "expect-sha") {
		t.Fatalf("want expect-sha mismatch error, got %v", err)
	}
	if verr := f.verify(); verr == nil {
		t.Fatal("verify succeeded although attest refused; an attestation was stored")
	}
}

func TestAttestRequiresPinnedImageDigest(t *testing.T) {
	f := newAttestFixture(t)
	for _, bad := range []string{"", "ghcr.io/x/y:latest", "sha256:short"} {
		args := f.attestArgs()
		for i, a := range args {
			if a == testImageDigest {
				args[i] = bad
			}
		}
		if err := cmdAttest(context.Background(), args); err == nil {
			t.Errorf("image digest %q: want error, got nil", bad)
		}
	}
}

func TestAttestRejectsBadArguments(t *testing.T) {
	f := newAttestFixture(t)
	cases := map[string]func([]string) []string{
		"empty checks":        func(a []string) []string { return replaceArg(a, "--checks", "") },
		"missing signing key": func(a []string) []string { return replaceArg(a, "--signing-key", "") },
		"unknown check":       func(a []string) []string { return replaceArg(a, "--checks", "shellcheck,go-tset") },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			if err := cmdAttest(context.Background(), mutate(f.attestArgs())); err == nil {
				t.Fatal("want error, got nil")
			}
			if err := f.verify(); err == nil {
				t.Fatal("an attestation was stored despite the error")
			}
		})
	}
}

func replaceArg(args []string, flagName, value string) []string {
	out := append([]string(nil), args...)
	for i := 0; i+1 < len(out); i++ {
		if out[i] == flagName {
			out[i+1] = value
		}
	}
	return out
}

// Checks run repo code that can write to the working tree. The attestation
// must cover the committed tree, so edits after the commit change nothing.
func TestAttestHashesCommittedTreeNotWorkingFiles(t *testing.T) {
	f := newAttestFixture(t)
	if err := os.WriteFile(filepath.Join(f.repo, "run.sh"), []byte("#!/bin/sh\necho tampered\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cmdAttest(context.Background(), f.attestArgs()); err != nil {
		t.Fatalf("attest: %v", err)
	}
	if err := f.verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
}
