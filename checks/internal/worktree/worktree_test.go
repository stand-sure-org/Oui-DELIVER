package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParseRemoteSlug(t *testing.T) {
	cases := map[string]string{
		"git@github.com:stand-sure-org/Oui-DELIVER.git":   "stand-sure-org/Oui-DELIVER",
		"https://github.com/stand-sure-org/Oui-DELIVER":   "stand-sure-org/Oui-DELIVER",
		"https://github.com/stand-sure-org/Oui-DELIVER.git": "stand-sure-org/Oui-DELIVER",
	}
	for in, want := range cases {
		if got := ParseRemoteSlug(in); got != want {
			t.Fatalf("ParseRemoteSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWorktreeCreateAndCleanup(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "feat/test")
	runGit(t, repo, "config", "core.hooksPath", "/dev/null")
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "config", "user.name", "Test")
	runGit(t, repo, "config", "commit.gpgsign", "false")

	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "v1")

	// Dirty the working tree — detached worktree must still contain committed v1.
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wt, err := Create(ctx, repo, "HEAD")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(wt.Path, "file.txt"))
	if err != nil {
		t.Fatalf("read worktree file: %v", err)
	}
	if string(data) != "v1\n" {
		t.Fatalf("expected committed v1, got %q", string(data))
	}
	if wt.GitCommonDir == "" {
		t.Fatalf("expected non-empty GitCommonDir")
	}

	wtPath := wt.Path
	if err := wt.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree path %s to be removed", wtPath)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, string(out))
	}
}
