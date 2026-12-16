package hasher

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCategorizeFilesIncludesModernLockfiles(t *testing.T) {
	tests := []struct {
		name     string
		files    []string
		wantDeps bool
		wantDocs bool
		wantSrc  bool
		wantCfg  bool
	}{
		{
			name:     "docs only",
			files:    []string{"README.md", "docs/guide.md", "CHANGELOG.md"},
			wantDocs: true,
		},
		{
			name:     "uv.lock counts as deps",
			files:    []string{"uv.lock"},
			wantDeps: true,
		},
		{
			name:     "bun.lock text format counts as deps",
			files:    []string{"apps/web/bun.lock"},
			wantDeps: true,
		},
		{
			name:    "github workflow counts as config",
			files:   []string{".github/workflows/ci.yml"},
			wantCfg: true,
		},
		{
			name:    "go source counts as source",
			files:   []string{"cmd/app/main.go"},
			wantSrc: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CategorizeFiles(tc.files)
			if got.DepsChanged != tc.wantDeps || got.DocsOnly != tc.wantDocs || got.SourceChanged != tc.wantSrc || got.ConfigChanged != tc.wantCfg {
				t.Fatalf("CategorizeFiles(%v) = %+v, want deps=%t docs=%t src=%t cfg=%t",
					tc.files, got, tc.wantDeps, tc.wantDocs, tc.wantSrc, tc.wantCfg)
			}
		})
	}
}

func TestComputeInputHashDeterminismAndInvariance(t *testing.T) {
	repo := initTestRepo(t)
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	// Initial commit with shell script, lockfile, and README.
	writeAndCommit(t, repo, map[string]string{
		"scripts/hello.sh": "#!/usr/bin/env bash\necho hi\n",
		"uv.lock":          "version = 1\n",
		"README.md":        "# initial\n",
	}, "initial")

	sh1, err := ComputeInputHash(ctx, InputHashOptions{
		RepoDir: repo, Ref: "HEAD", Check: CheckShellcheck, ImageDigest: "sha256:aaa", Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("shellcheck hash 1: %v", err)
	}
	if sh1.MatchedFiles != 1 {
		t.Fatalf("expected 1 matched shell script, got %d", sh1.MatchedFiles)
	}

	gl1, err := ComputeInputHash(ctx, InputHashOptions{
		RepoDir: repo, Ref: "HEAD", Check: CheckGitleaks, ImageDigest: "sha256:aaa", Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("gitleaks hash 1: %v", err)
	}

	vuln1, err := ComputeInputHash(ctx, InputHashOptions{
		RepoDir: repo, Ref: "HEAD", Check: CheckVulnerabilities, ImageDigest: "sha256:aaa", Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("vuln hash 1: %v", err)
	}
	if vuln1.TimeBucket != "2026-12-15" {
		t.Fatalf("expected time bucket 2026-12-15, got %q", vuln1.TimeBucket)
	}

	// Commit 2: docs-only edit. Shellcheck & vulnerabilities MUST remain identical,
	// while gitleaks (commit-bound) MUST change.
	writeAndCommit(t, repo, map[string]string{
		"README.md": "# updated docs only\n",
	}, "docs edit")

	sh2, err := ComputeInputHash(ctx, InputHashOptions{
		RepoDir: repo, Ref: "HEAD", Check: CheckShellcheck, ImageDigest: "sha256:aaa", Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("shellcheck hash 2: %v", err)
	}
	if sh2.InputHash != sh1.InputHash {
		t.Fatalf("shellcheck hash changed on docs-only edit: %s != %s", sh2.InputHash, sh1.InputHash)
	}

	gl2, err := ComputeInputHash(ctx, InputHashOptions{
		RepoDir: repo, Ref: "HEAD", Check: CheckGitleaks, ImageDigest: "sha256:aaa", Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("gitleaks hash 2: %v", err)
	}
	if gl2.InputHash == gl1.InputHash {
		t.Fatalf("gitleaks hash should change on new commit SHA")
	}

	// Next day: time-sensitive vulnerabilities hash MUST change even without repo edits.
	vulnNextDay, err := ComputeInputHash(ctx, InputHashOptions{
		RepoDir: repo, Ref: "HEAD", Check: CheckVulnerabilities, ImageDigest: "sha256:aaa", Now: fixedNow.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("vuln next day: %v", err)
	}
	if vulnNextDay.InputHash == vuln1.InputHash {
		t.Fatalf("vulnerabilities hash should rotate on next UTC day")
	}

	// Image digest bump MUST invalidate shellcheck hash.
	shNewImg, err := ComputeInputHash(ctx, InputHashOptions{
		RepoDir: repo, Ref: "HEAD", Check: CheckShellcheck, ImageDigest: "sha256:bbb", Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("shellcheck new image: %v", err)
	}
	if shNewImg.InputHash == sh1.InputHash {
		t.Fatalf("shellcheck hash should change when image digest changes")
	}
}

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runCmd(t, dir, "git", "init", "-b", "feat/test")
	runCmd(t, dir, "git", "config", "core.hooksPath", "/dev/null")
	runCmd(t, dir, "git", "config", "user.email", "test@example.com")
	runCmd(t, dir, "git", "config", "user.name", "Test")
	runCmd(t, dir, "git", "config", "commit.gpgsign", "false")
	return dir
}

func writeAndCommit(t *testing.T, repo string, files map[string]string, msg string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runCmd(t, repo, "git", "add", "-A")
	runCmd(t, repo, "git", "commit", "-m", msg)
}

func runCmd(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, string(out))
	}
}
