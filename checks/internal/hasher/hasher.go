package hasher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
)

// Supported check names.
const (
	CheckShellcheck      = "shellcheck"
	CheckGitleaks        = "gitleaks"
	CheckSemgrep         = "semgrep"
	CheckLicenses        = "licenses"
	CheckVulnerabilities = "vulnerabilities"
	CheckOutdated        = "outdated"
	CheckBuildAndTest    = "build-and-test"
	CheckLint            = "lint"
	CheckGoTest          = "go-test"
	CheckGoLint          = "go-lint"
	CheckGoVuln          = "govulncheck"
	CheckGoFmt           = "gofmt"
	CheckNodeAudit       = "node-audit"
	CheckNodeOutdated    = "node-outdated"
	CheckPythonAudit     = "python-audit"
	CheckPythonLicenses  = "python-licenses"
	CheckPythonOutdated  = "python-outdated"
)

// AllChecks lists every recognized check name.
var AllChecks = []string{
	CheckShellcheck,
	CheckGitleaks,
	CheckSemgrep,
	CheckLicenses,
	CheckVulnerabilities,
	CheckOutdated,
	CheckBuildAndTest,
	CheckLint,
	CheckGoTest,
	CheckGoLint,
	CheckGoVuln,
	CheckGoFmt,
	CheckNodeAudit,
	CheckNodeOutdated,
	CheckPythonAudit,
	CheckPythonLicenses,
	CheckPythonOutdated,
}

// TimeSensitive returns true if a check's result can change over time even when
// repository files are unchanged (e.g. newly disclosed CVEs or package releases).
func TimeSensitive(check string) bool {
	switch check {
	case CheckVulnerabilities, CheckOutdated,
		CheckGoVuln, CheckNodeAudit, CheckNodeOutdated,
		CheckPythonAudit, CheckPythonOutdated:
		return true
	default:
		return false
	}
}

// DefaultMaxAge returns the default attestation TTL for a check (0 = indefinite
// for the same image digest and input hash).
func DefaultMaxAge(check string) time.Duration {
	if TimeSensitive(check) {
		return 24 * time.Hour
	}
	return 0
}

// ChangeCategories mirrors .github/actions/detect-changes outputs while fixing
// lockfile gaps (e.g. uv.lock, bun.lock).
type ChangeCategories struct {
	DepsChanged   bool `json:"deps_changed"`
	SourceChanged bool `json:"source_changed"`
	ConfigChanged bool `json:"config_changed"`
	DocsOnly      bool `json:"docs_only"`
}

// TreeEntry represents a single blob in git ls-tree output.
type TreeEntry struct {
	Mode string
	Type string
	OID  string
	Path string
}

// InputHashOptions configures deterministic per-check input hashing.
type InputHashOptions struct {
	RepoDir     string
	Ref         string            // defaults to HEAD
	Check       string            // check name
	ImageDigest string            // pinned check image digest (e.g. sha256:...)
	Config      map[string]string // optional check configuration overrides
	// ExtraPaths are repo-relative files the check reads beyond its usual
	// inputs, such as a custom-named audit config. Each is hashed whether or
	// not the per-check filter matches it; a missing one is recorded as such.
	ExtraPaths []string
	Now        time.Time // defaults to time.Now().UTC()
}

// InputHashResult contains the computed content-addressed hash and metadata.
type InputHashResult struct {
	Check        string `json:"check"`
	CommitSHA    string `json:"commit_sha"`
	TreeSHA      string `json:"tree_sha"`
	ImageDigest  string `json:"image_digest"`
	TimeBucket   string `json:"time_bucket,omitempty"`
	InputHash    string `json:"input_hash"`
	MatchedFiles int    `json:"matched_files"`
}

// CategorizeFiles classifies a list of changed file paths into dependency,
// source, config, and docs-only buckets.
func CategorizeFiles(files []string) ChangeCategories {
	var deps, source, config, docs bool
	for _, raw := range files {
		f := strings.TrimSpace(raw)
		if f == "" {
			continue
		}
		switch {
		case isDependencyFile(f):
			deps = true
		case isConfigFile(f):
			config = true
		case isDocFile(f):
			docs = true
		default:
			source = true
		}
	}
	return ChangeCategories{
		DepsChanged:   deps,
		SourceChanged: source,
		ConfigChanged: config,
		DocsOnly:      docs && !deps && !source && !config,
	}
}

func isDependencyFile(p string) bool {
	base := path.Base(p)
	ext := strings.ToLower(path.Ext(base))
	switch ext {
	case ".csproj", ".fsproj", ".vbproj":
		return true
	}
	switch base {
	case "Directory.Build.props", "Directory.Packages.props",
		"packages.lock.json", "NuGet.Config", "nuget.config",
		"package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml",
		"bun.lock", "bun.lockb",
		"pyproject.toml", "uv.lock", "poetry.lock", "Pipfile", "Pipfile.lock",
		"setup.py", "setup.cfg",
		"go.mod", "go.sum",
		"mix.exs", "mix.lock",
		"Cargo.toml", "Cargo.lock",
		"deno.json", "deno.jsonc", "deno.lock", "jsr.json":
		return true
	}
	if strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt") {
		return true
	}
	return false
}

func isConfigFile(p string) bool {
	if strings.HasPrefix(p, ".github/") {
		return true
	}
	base := path.Base(p)
	if base == "Dockerfile" || base == ".dockerignore" || strings.HasPrefix(base, "docker-compose") {
		return true
	}
	ext := strings.ToLower(path.Ext(base))
	return ext == ".yml" || ext == ".yaml"
}

func isDocFile(p string) bool {
	if strings.HasPrefix(p, "docs/") || strings.HasPrefix(p, "doc/") {
		return true
	}
	base := path.Base(p)
	ext := strings.ToLower(path.Ext(base))
	switch ext {
	case ".md", ".txt", ".rst":
		return true
	}
	for _, prefix := range []string{"LICENSE", "CHANGELOG", "CONTRIBUTING"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}

func isRelevantForCheck(check, p string) bool {
	base := path.Base(p)
	switch check {
	case CheckShellcheck:
		return strings.HasSuffix(p, ".sh") || base == ".shellcheckrc"
	case CheckGitleaks:
		return base == ".gitleaks.toml" || base == ".gitleaksignore"
	case CheckSemgrep:
		if strings.HasPrefix(base, ".semgrep") {
			return true
		}
		return !isDocFile(p)
	case CheckLicenses, CheckPythonLicenses:
		if isDependencyFile(p) {
			return true
		}
		return strings.Contains(base, "allowed-licenses") || strings.Contains(base, "ignored-packages")
	case CheckVulnerabilities, CheckGoVuln, CheckNodeAudit, CheckPythonAudit:
		if isDependencyFile(p) {
			return true
		}
		// govulncheck analyzes reachable Go call graphs, so .go files affect it too.
		if check == CheckGoVuln && strings.HasSuffix(p, ".go") {
			return true
		}
		return strings.Contains(base, "audit-ci") || strings.Contains(base, "ignored-packages")
	case CheckOutdated, CheckNodeOutdated, CheckPythonOutdated:
		if isDependencyFile(p) {
			return true
		}
		return strings.Contains(base, "ignored-packages") || base == ".ncurc.json" || base == ".ncurc.cjs"
	case CheckGoTest, CheckGoLint, CheckGoFmt:
		return strings.HasSuffix(p, ".go") || base == "go.mod" || base == "go.sum" ||
			base == "go.work" || base == "go.work.sum" || strings.HasPrefix(base, ".golangci")
	case CheckBuildAndTest, CheckLint:
		return !isDocFile(p)
	default:
		// Conservative fallback for custom/unknown check names: hash everything.
		return true
	}
}

// ResolveCommit resolves ref to its 40-char commit SHA and tree SHA.
func ResolveCommit(ctx context.Context, repoDir, ref string) (commitSHA, treeSHA string, err error) {
	if ref == "" {
		ref = "HEAD"
	}
	out, err := runGit(ctx, repoDir, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", "", fmt.Errorf("resolve commit %q: %w", ref, err)
	}
	commitSHA = strings.TrimSpace(out)

	out, err = runGit(ctx, repoDir, "rev-parse", "--verify", commitSHA+"^{tree}")
	if err != nil {
		return "", "", fmt.Errorf("resolve tree for %s: %w", commitSHA, err)
	}
	treeSHA = strings.TrimSpace(out)
	return commitSHA, treeSHA, nil
}

// ListTree reads all blobs in the git tree at commitSHA using NUL-delimited output.
func ListTree(ctx context.Context, repoDir, commitSHA string) ([]TreeEntry, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "ls-tree", "-r", "-z", commitSHA)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w (%s)", commitSHA, err, strings.TrimSpace(stderr.String()))
	}

	var entries []TreeEntry
	for _, rec := range bytes.Split(stdout.Bytes(), []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tab := bytes.IndexByte(rec, '\t')
		if tab < 0 {
			continue
		}
		meta := strings.Fields(string(rec[:tab]))
		if len(meta) < 3 {
			continue
		}
		entries = append(entries, TreeEntry{
			Mode: meta[0],
			Type: meta[1],
			OID:  meta[2],
			Path: string(rec[tab+1:]),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	return entries, nil
}

// ChangedFiles returns files changed between baseRef and headRef (three-dot diff).
func ChangedFiles(ctx context.Context, repoDir, baseRef, headRef string) ([]string, error) {
	if headRef == "" {
		headRef = "HEAD"
	}
	var args []string
	if baseRef != "" {
		args = []string{"diff", "--name-only", baseRef + "..." + headRef}
	} else {
		args = []string{"diff", "--name-only", headRef + "~1", headRef}
	}
	out, err := runGit(ctx, repoDir, args...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

// ComputeInputHash computes the deterministic content-addressed hash for a check.
func ComputeInputHash(ctx context.Context, opts InputHashOptions) (*InputHashResult, error) {
	if opts.Check == "" {
		return nil, fmt.Errorf("check name is required")
	}
	commitSHA, treeSHA, err := ResolveCommit(ctx, opts.RepoDir, opts.Ref)
	if err != nil {
		return nil, err
	}
	entries, err := ListTree(ctx, opts.RepoDir, commitSHA)
	if err != nil {
		return nil, err
	}

	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	timeBucket := ""
	if TimeSensitive(opts.Check) {
		timeBucket = now.Format("2006-01-02")
	}

	cfgJSON := "{}"
	if len(opts.Config) > 0 {
		b, err := json.Marshal(opts.Config) // Go sorts map keys deterministically
		if err != nil {
			return nil, fmt.Errorf("marshal config: %w", err)
		}
		cfgJSON = string(b)
	}

	h := sha256.New()
	fmt.Fprintf(h, "oui-check-input/v1\n")
	fmt.Fprintf(h, "check=%s\n", opts.Check)
	fmt.Fprintf(h, "image=%s\n", opts.ImageDigest)
	fmt.Fprintf(h, "bucket=%s\n", timeBucket)
	fmt.Fprintf(h, "config=%s\n", cfgJSON)

	// gitleaks scans commit history, so bind directly to the commit SHA.
	if opts.Check == CheckGitleaks {
		fmt.Fprintf(h, "commit=%s\n", commitSHA)
	}

	var pkgDirs map[string]bool
	if opts.Check == CheckGoTest {
		pkgDirs = goPackageDirs(entries)
	}

	matched := 0
	for _, e := range entries {
		if !isRelevantForCheck(opts.Check, e.Path) && !underGoPackageDir(pkgDirs, e.Path) {
			continue
		}
		fmt.Fprintf(h, "blob %s %s %s\n", e.Mode, e.OID, e.Path)
		matched++
	}

	// Extra paths come after the filtered blobs, in sorted order, so adding
	// none leaves every existing hash unchanged.
	extras := make([]string, 0, len(opts.ExtraPaths))
	for _, p := range opts.ExtraPaths {
		if p = CleanRepoPath(p); p != "" {
			extras = append(extras, p)
		}
	}
	sort.Strings(extras)
	extras = slices.Compact(extras)
	for _, p := range extras {
		found := false
		for _, e := range entries {
			if e.Path == p {
				fmt.Fprintf(h, "extra %s %s %s\n", e.Mode, e.OID, e.Path)
				found = true
				break
			}
		}
		if !found {
			fmt.Fprintf(h, "extra missing %s\n", p)
		}
	}

	return &InputHashResult{
		Check:        opts.Check,
		CommitSHA:    commitSHA,
		TreeSHA:      treeSHA,
		ImageDigest:  opts.ImageDigest,
		TimeBucket:   timeBucket,
		InputHash:    hex.EncodeToString(h.Sum(nil)),
		MatchedFiles: matched,
	}, nil
}

func runGit(ctx context.Context, repoDir string, args ...string) (string, error) {
	fullArgs := append([]string{"-C", repoDir}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// CleanRepoPath canonicalizes a repo-relative path so "./a/b", "a//b" and
// "a/b" hash alike. It returns "" for an empty path or the repo root.
func CleanRepoPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = path.Clean(strings.TrimPrefix(p, "./"))
	if p == "." {
		return ""
	}
	return p
}

// goPackageDirs returns every directory that directly holds a .go file.
func goPackageDirs(entries []TreeEntry) map[string]bool {
	dirs := map[string]bool{}
	for _, e := range entries {
		if strings.HasSuffix(e.Path, ".go") {
			dirs[path.Dir(e.Path)] = true
		}
	}
	return dirs
}

// underGoPackageDir reports whether p lies in or below a Go package
// directory. go test can read any such file: testdata fixtures, and
// //go:embed patterns, which may only name files in the package directory
// or below it. Files a test reaches through ".." are not covered.
func underGoPackageDir(dirs map[string]bool, p string) bool {
	if len(dirs) == 0 {
		return false
	}
	for d := path.Dir(p); ; d = path.Dir(d) {
		if dirs[d] {
			return true
		}
		if d == "." || d == "/" {
			return false
		}
	}
}
