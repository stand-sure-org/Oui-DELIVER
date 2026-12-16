package worktree

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Worktree represents a detached git worktree pinned to a specific commit SHA.
type Worktree struct {
	Path         string
	RepoRoot     string
	GitCommonDir string
	CommitSHA    string
	RepoSlug     string
}

// Create checks out a detached git worktree at ref in a temporary directory.
// Symlinks on the temporary path and git common dir are resolved so container
// bind mounts match the path written into the worktree's .git file.
func Create(ctx context.Context, repoDir, ref string) (*Worktree, error) {
	if ref == "" {
		ref = "HEAD"
	}

	repoRoot, err := gitOut(ctx, repoDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("find repo root: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(repoRoot); err == nil {
		repoRoot = resolved
	}

	commonDir, err := gitOut(ctx, repoRoot, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("find git common dir: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(commonDir); err == nil {
		commonDir = resolved
	}

	commitSHA, err := gitOut(ctx, repoRoot, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("resolve commit %q: %w", ref, err)
	}

	tmpBase, err := os.MkdirTemp("", fmt.Sprintf("oui-check-%s-", shortSHA(commitSHA)))
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(tmpBase); err == nil {
		tmpBase = resolved
	}
	wtPath := filepath.Join(tmpBase, "src")

	if _, err := gitOut(ctx, repoRoot, "worktree", "add", "--detach", "--quiet", wtPath, commitSHA); err != nil {
		_ = os.RemoveAll(tmpBase)
		return nil, fmt.Errorf("git worktree add %s: %w", commitSHA, err)
	}

	return &Worktree{
		Path:         wtPath,
		RepoRoot:     repoRoot,
		GitCommonDir: commonDir,
		CommitSHA:    commitSHA,
		RepoSlug:     DetectRepoSlug(ctx, repoRoot),
	}, nil
}

// Cleanup removes the detached worktree and its parent temporary directory.
func (w *Worktree) Cleanup() error {
	if w == nil || w.Path == "" {
		return nil
	}
	var firstErr error
	if w.RepoRoot != "" {
		if _, err := gitOut(context.Background(), w.RepoRoot, "worktree", "remove", "--force", w.Path); err != nil {
			firstErr = err
		}
		_, _ = gitOut(context.Background(), w.RepoRoot, "worktree", "prune")
	}
	parent := filepath.Dir(w.Path)
	if err := os.RemoveAll(parent); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// DetectRepoSlug extracts "<owner>/<repo>" from origin remote URL if available,
// falling back to the repository directory basename.
func DetectRepoSlug(ctx context.Context, repoDir string) string {
	url, err := gitOut(ctx, repoDir, "remote", "get-url", "origin")
	if err == nil && url != "" {
		if slug := ParseRemoteSlug(url); slug != "" {
			return slug
		}
	}
	root, err := gitOut(ctx, repoDir, "rev-parse", "--show-toplevel")
	if err == nil && root != "" {
		return filepath.Base(root)
	}
	return filepath.Base(repoDir)
}

// ParseRemoteSlug normalizes SSH or HTTPS git remote URLs into "owner/repo".
func ParseRemoteSlug(remote string) string {
	s := strings.TrimSpace(remote)
	s = strings.TrimSuffix(s, ".git")
	// git@github.com:owner/repo
	if idx := strings.Index(s, ":"); idx != -1 && !strings.Contains(s, "://") {
		return strings.TrimPrefix(s[idx+1:], "/")
	}
	// https://github.com/owner/repo
	if idx := strings.Index(s, "://"); idx != -1 {
		rest := s[idx+3:]
		if slash := strings.Index(rest, "/"); slash != -1 {
			return strings.Trim(rest[slash+1:], "/")
		}
	}
	return ""
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}
