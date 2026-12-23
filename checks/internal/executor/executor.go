package executor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/hasher"
)

// Options controls in-container check execution.
type Options struct {
	WorkDir            string
	SubDir             string
	GitCommonDir       string
	ShellcheckSeverity string
	GitleaksDepth      int
	SemgrepConfig      string
	GoTestFlags        string
	AuditLevel         string
	AuditConfigPath    string
	OutdatedTarget     string
	IgnoredOutdated    string
	// OutdatedCooldownDays is the grace period: releases younger than this
	// are not reported (ncu --cooldown). 0 disables it.
	OutdatedCooldownDays int
	UseBun               bool
	AllowedLicenses      string
	Stdout               io.Writer
	Stderr               io.Writer
}

func (o Options) targetDir() string {
	base := o.WorkDir
	if base == "" {
		base = "."
	}
	if o.SubDir != "" && o.SubDir != "." {
		return filepath.Join(base, o.SubDir)
	}
	return base
}

// Run executes a named check directly in the current environment (typically
// inside an oui-checks-* container image).
func Run(ctx context.Context, check string, opts Options) error {
	if opts.WorkDir == "" {
		opts.WorkDir = "."
	}
	switch check {
	case hasher.CheckShellcheck:
		return runShellcheck(ctx, opts)
	case hasher.CheckGitleaks:
		return runGitleaks(ctx, opts)
	case hasher.CheckSemgrep:
		return runSemgrep(ctx, opts)
	case hasher.CheckGoTest:
		return runGoTest(ctx, opts)
	case hasher.CheckGoLint:
		return runGoLint(ctx, opts)
	case hasher.CheckGoVuln:
		return runGoVuln(ctx, opts)
	case hasher.CheckGoFmt:
		return runGoFmt(ctx, opts)
	case hasher.CheckNodeAudit:
		return runNodeAudit(ctx, opts)
	case hasher.CheckNodeOutdated:
		return runNodeOutdated(ctx, opts)
	case hasher.CheckPythonAudit:
		return runPythonAudit(ctx, opts)
	case hasher.CheckPythonOutdated:
		return runPythonOutdated(ctx, opts)
	case hasher.CheckPythonLicenses:
		return runPythonLicenses(ctx, opts)
	case hasher.CheckBuildAndTest:
		return dispatchByEcosystem(ctx, opts, runGoTest, nil, nil)
	case hasher.CheckLint:
		return dispatchByEcosystem(ctx, opts, runGoLint, nil, nil)
	case hasher.CheckVulnerabilities:
		return dispatchByEcosystem(ctx, opts, runGoVuln, runNodeAudit, runPythonAudit)
	case hasher.CheckOutdated:
		return dispatchByEcosystem(ctx, opts, nil, runNodeOutdated, runPythonOutdated)
	case hasher.CheckLicenses:
		return dispatchByEcosystem(ctx, opts, nil, nil, runPythonLicenses)
	default:
		return fmt.Errorf("unsupported check %q", check)
	}
}

func dispatchByEcosystem(
	ctx context.Context,
	opts Options,
	goFn, nodeFn, pyFn func(context.Context, Options) error,
) error {
	dir := opts.targetDir()
	switch {
	case fileExists(filepath.Join(dir, "go.mod")) && goFn != nil:
		return goFn(ctx, opts)
	case fileExists(filepath.Join(dir, "package.json")) && nodeFn != nil:
		return nodeFn(ctx, opts)
	case fileExists(filepath.Join(dir, "pyproject.toml")) && pyFn != nil:
		return pyFn(ctx, opts)
	default:
		return fmt.Errorf("could not auto-detect supported ecosystem in %s (specify an explicit check name like go-test, node-audit, or python-audit)", dir)
	}
}

func runShellcheck(ctx context.Context, opts Options) error {
	severity := opts.ShellcheckSeverity
	if severity == "" {
		severity = "warning"
	}

	files, err := listShellScripts(ctx, opts.targetDir())
	if err != nil {
		return err
	}
	if len(files) == 0 {
		fmt.Fprintln(opts.Stdout, "shellcheck: no *.sh files found; skipping")
		return nil
	}

	args := append([]string{"--severity=" + severity, "--color=never"}, files...)
	return runStreaming(ctx, opts.targetDir(), nil, opts.Stdout, opts.Stderr, "shellcheck", args...)
}

func listShellScripts(ctx context.Context, workDir string) ([]string, error) {
	_ = markSafeDirectory(ctx, workDir)
	cmd := exec.CommandContext(ctx, "git", "-C", workDir, "ls-files", "-z", "*.sh")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err == nil {
		var out []string
		for _, rec := range bytes.Split(stdout.Bytes(), []byte{0}) {
			if len(rec) > 0 {
				out = append(out, string(rec))
			}
		}
		return out, nil
	}

	var out []string
	err := filepath.WalkDir(workDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == ".venv") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".sh") {
			rel, _ := filepath.Rel(workDir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

func runGitleaks(ctx context.Context, opts Options) error {
	depth := opts.GitleaksDepth
	if depth <= 0 {
		depth = 10
	}
	_ = markSafeDirectory(ctx, opts.WorkDir)
	if opts.GitCommonDir != "" {
		_ = markSafeDirectory(ctx, opts.GitCommonDir)
	}
	_ = markSafeDirectory(ctx, "*")

	args := []string{
		"git",
		"--no-banner",
		"--redact",
		fmt.Sprintf("--log-opts=-n %d", depth),
		opts.WorkDir,
	}
	return runStreaming(ctx, opts.WorkDir, nil, opts.Stdout, opts.Stderr, "gitleaks", args...)
}

func runSemgrep(ctx context.Context, opts Options) error {
	cfg := opts.SemgrepConfig
	if cfg == "" {
		cfg = "auto"
	}
	_ = markSafeDirectory(ctx, "*")
	return runStreaming(ctx, opts.targetDir(), nil, opts.Stdout, opts.Stderr, "semgrep", "scan", "--config", cfg, "--error", "--quiet")
}

// --- Go checks ---

func runGoTest(ctx context.Context, opts Options) error {
	dir := opts.targetDir()
	_ = markSafeDirectory(ctx, "*")
	if err := runStreaming(ctx, dir, nil, opts.Stdout, opts.Stderr, "go", "mod", "download"); err != nil {
		return err
	}
	if err := runStreaming(ctx, dir, nil, opts.Stdout, opts.Stderr, "go", "mod", "verify"); err != nil {
		return err
	}
	// Build into a temp dir: the work dir may be read-only, and a lone main
	// package would otherwise get its binary written next to the sources.
	binDir, err := os.MkdirTemp("", "oui-go-build-")
	if err != nil {
		return fmt.Errorf("go build temp dir: %w", err)
	}
	defer os.RemoveAll(binDir)
	if err := runStreaming(ctx, dir, nil, opts.Stdout, opts.Stderr, "go", "build", "-o", binDir+string(os.PathSeparator), "./..."); err != nil {
		return err
	}
	if err := runStreaming(ctx, dir, nil, opts.Stdout, opts.Stderr, "go", "vet", "./..."); err != nil {
		return err
	}
	flags := strings.Fields(opts.GoTestFlags)
	if len(flags) == 0 {
		flags = []string{"-race", "-count=1"}
	}
	args := append([]string{"test"}, flags...)
	args = append(args, "./...")
	return runStreaming(ctx, dir, nil, opts.Stdout, opts.Stderr, "go", args...)
}

func runGoLint(ctx context.Context, opts Options) error {
	dir := opts.targetDir()
	_ = markSafeDirectory(ctx, "*")
	return runStreaming(ctx, dir, nil, opts.Stdout, opts.Stderr, "golangci-lint", "run")
}

func runGoVuln(ctx context.Context, opts Options) error {
	dir := opts.targetDir()
	_ = markSafeDirectory(ctx, "*")
	return runStreaming(ctx, dir, nil, opts.Stdout, opts.Stderr, "govulncheck", "./...")
}

func runGoFmt(ctx context.Context, opts Options) error {
	dir := opts.targetDir()
	cmd := exec.CommandContext(ctx, "gofmt", "-l", ".")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("gofmt: %w", err)
	}
	unformatted := strings.TrimSpace(string(out))
	if unformatted != "" {
		fmt.Fprintf(opts.Stderr, "Files not formatted with gofmt:\n%s\n", unformatted)
		return fmt.Errorf("unformatted Go files found")
	}
	fmt.Fprintln(opts.Stdout, "gofmt: all Go files are properly formatted")
	return nil
}

// --- Node / Bun checks ---

// prepareNodeWorkspace copies only manifest/lock/config files into a writable
// Linux-native directory keyed by lockfile hash so the detached worktree stays
// 100% read-only and node_modules never touches macOS VirtioFS.
func prepareNodeWorkspace(srcDir string) (string, error) {
	candidates := []string{
		"package.json", "package-lock.json", "npm-shrinkwrap.json",
		"bun.lock", "bun.lockb", "yarn.lock", "pnpm-lock.yaml",
		".npmrc", ".ncurc.json", ".ncurc.cjs",
	}
	h := sha256.New()
	var copied []string
	for _, name := range candidates {
		p := filepath.Join(srcDir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		fmt.Fprintf(h, "%s:%d\n", name, len(data))
		h.Write(data)
		copied = append(copied, name)
	}
	if len(copied) == 0 {
		return "", fmt.Errorf("no package.json found in %s", srcDir)
	}

	key := hex.EncodeToString(h.Sum(nil))[:16]
	base := "/cache/node-work"
	if err := os.MkdirAll(base, 0o755); err != nil {
		base = filepath.Join(os.TempDir(), "oui-node-work")
	}
	ws := filepath.Join(base, key)
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return "", fmt.Errorf("mkdir node workspace: %w", err)
	}
	for _, name := range copied {
		data, err := os.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(ws, name), data, 0o644); err != nil {
			return "", err
		}
	}
	return ws, nil
}

func runNodeAudit(ctx context.Context, opts Options) error {
	srcDir := opts.targetDir()
	ws, err := prepareNodeWorkspace(srcDir)
	if err != nil {
		return err
	}

	if opts.UseBun || (!fileExists(filepath.Join(ws, "package-lock.json")) && (fileExists(filepath.Join(ws, "bun.lock")) || fileExists(filepath.Join(ws, "bun.lockb")))) {
		return runStreaming(ctx, ws, nil, opts.Stdout, opts.Stderr, "bun", "audit")
	}

	var args []string
	if opts.AuditConfigPath != "" {
		cfgPath := opts.AuditConfigPath
		if !filepath.IsAbs(cfgPath) {
			cfgPath = filepath.Join(opts.WorkDir, cfgPath)
		}
		if fileExists(cfgPath) {
			args = append(args, "--config", cfgPath)
		}
	}
	if len(args) == 0 {
		cfgBytes, err := buildAuditCIConfig(opts.AuditLevel)
		if err != nil {
			return err
		}
		genCfg := filepath.Join(ws, ".oui-audit-ci.json")
		if err := os.WriteFile(genCfg, cfgBytes, 0o644); err != nil {
			return fmt.Errorf("write generated audit-ci config: %w", err)
		}
		args = append(args, "--config", genCfg)
	}
	return runStreaming(ctx, ws, nil, opts.Stdout, opts.Stderr, "audit-ci", args...)
}

// buildAuditCIConfig generates an audit-ci v8 JSON config containing strictly
// one severity key (v8 includes all higher severities automatically).
func buildAuditCIConfig(level string) ([]byte, error) {
	if level == "" {
		level = "moderate"
	}
	switch level {
	case "low", "moderate", "high", "critical":
		return json.Marshal(map[string]bool{level: true})
	default:
		return nil, fmt.Errorf("invalid audit level %q (expected: low, moderate, high, critical)", level)
	}
}

func runNodeOutdated(ctx context.Context, opts Options) error {
	srcDir := opts.targetDir()
	ws, err := prepareNodeWorkspace(srcDir)
	if err != nil {
		return err
	}
	return runStreaming(ctx, ws, nil, opts.Stdout, opts.Stderr, "ncu", nodeOutdatedArgs(opts)...)
}

// nodeOutdatedArgs builds the npm-check-updates arguments. --errorLevel 2
// exits non-zero when upgrades exist; level 1 only fails on errors, which let
// outdated packages pass.
func nodeOutdatedArgs(opts Options) []string {
	args := []string{"--errorLevel", "2"}
	if opts.OutdatedTarget != "" {
		args = append(args, "--target", opts.OutdatedTarget)
	}
	if opts.IgnoredOutdated != "" {
		args = append(args, "--reject", opts.IgnoredOutdated)
	}
	if opts.OutdatedCooldownDays > 0 {
		args = append(args, "--cooldown", strconv.Itoa(opts.OutdatedCooldownDays))
	}
	return args
}

// --- Python (uv) checks ---

func pythonVenvEnv(srcDir string) []string {
	lockPath := filepath.Join(srcDir, "uv.lock")
	h := sha256.New()
	if data, err := os.ReadFile(lockPath); err == nil {
		h.Write(data)
	} else if data, err := os.ReadFile(filepath.Join(srcDir, "pyproject.toml")); err == nil {
		h.Write(data)
	}
	key := hex.EncodeToString(h.Sum(nil))[:16]
	venv := filepath.Join("/cache/uv-venv", key)
	return []string{
		"UV_PROJECT_ENVIRONMENT=" + venv,
		"VIRTUAL_ENV=" + venv,
	}
}

func runPythonAudit(ctx context.Context, opts Options) error {
	dir := opts.targetDir()
	env := pythonVenvEnv(dir)
	if err := runStreaming(ctx, dir, env, opts.Stdout, opts.Stderr, "uv", "sync", "--frozen", "--no-install-project"); err != nil {
		return err
	}
	return runStreaming(ctx, dir, env, opts.Stdout, opts.Stderr, "uv", "run", "--no-sync", "--with", "pip-audit", "pip-audit", "--desc", "on")
}

func runPythonOutdated(ctx context.Context, opts Options) error {
	dir := opts.targetDir()
	env := pythonVenvEnv(dir)
	return runStreaming(ctx, dir, env, opts.Stdout, opts.Stderr, "uv", "lock", "--check")
}

func runPythonLicenses(ctx context.Context, opts Options) error {
	dir := opts.targetDir()
	env := pythonVenvEnv(dir)
	if err := runStreaming(ctx, dir, env, opts.Stdout, opts.Stderr, "uv", "sync", "--frozen", "--no-install-project"); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, "uv", "run", "--no-sync", "--with", "pip-licenses", "pip-licenses", "--format=json")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("pip-licenses: %w", err)
	}

	pattern := opts.AllowedLicenses
	if pattern == "" {
		pattern = `(?i)MIT|Apache|BSD|ISC|PSF|Python|Unlicense|CC0|0BSD|WTFPL`
	} else if !strings.HasPrefix(pattern, "(?i)") {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Errorf("compile allowed licenses regex %q: %w", pattern, err)
	}

	var pkgs []struct {
		Name    string `json:"Name"`
		Version string `json:"Version"`
		License string `json:"License"`
	}
	if err := json.Unmarshal(out, &pkgs); err != nil {
		return fmt.Errorf("parse pip-licenses json: %w", err)
	}

	var disallowed []string
	for _, p := range pkgs {
		firstLine := strings.SplitN(p.License, "\n", 2)[0]
		if !re.MatchString(firstLine) {
			disallowed = append(disallowed, fmt.Sprintf("%s %s: %s", p.Name, p.Version, firstLine))
		}
	}
	if len(disallowed) > 0 {
		fmt.Fprintf(opts.Stderr, "Disallowed Python licenses found:\n%s\n", strings.Join(disallowed, "\n"))
		return fmt.Errorf("found %d packages with disallowed licenses", len(disallowed))
	}
	fmt.Fprintf(opts.Stdout, "python-licenses: %d packages verified against policy\n", len(pkgs))
	return nil
}

func runStreaming(ctx context.Context, dir string, extraEnv []string, stdout, stderr io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func markSafeDirectory(ctx context.Context, dir string) error {
	cmd := exec.CommandContext(ctx, "git", "config", "--global", "--add", "safe.directory", dir)
	return cmd.Run()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
