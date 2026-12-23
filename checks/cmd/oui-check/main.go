package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/attest"
	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/executor"
	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/hasher"
	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/runtime"
	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/store"
	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/worktree"
)

const version = "0.1.0-dev"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "hash":
		err = cmdHash(ctx, os.Args[2:])
	case "run":
		err = cmdRun(ctx, os.Args[2:])
	case "verify":
		err = cmdVerify(ctx, os.Args[2:])
	case "attest":
		err = cmdAttest(ctx, os.Args[2:])
	case "exec":
		err = cmdExec(ctx, os.Args[2:])
	case "keygen":
		err = cmdKeygen(ctx, os.Args[2:])
	case "doctor":
		err = cmdDoctor(ctx, os.Args[2:])
	case "version", "--version", "-v":
		fmt.Println("oui-check", version)
		return
	case "help", "-h", "--help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `oui-check %s — containerized merge checks with signed OCI attestation caching

Usage:
  oui-check <command> [flags]

Commands:
  hash     Compute deterministic per-check input hashes and change categories from git
  run      Run containerized checks on a detached git worktree with attestation caching
  verify   Verify a signed attestation in a local or GHCR OCI store (CI short-circuit gate)
  attest   Sign and store attestations for checks that already passed elsewhere (no container runtime)
  exec     Execute a check directly (entrypoint inside oui-checks-* container images)
  keygen   Generate an Ed25519 signing keypair and allowed_signers entry
  doctor   Inspect local runtimes (OrbStack/Docker, Apple container, Podman), oras, and gh auth
  version  Print version
`, version)
}

func cmdHash(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("hash", flag.ContinueOnError)
	repoDir := fs.String("repo", ".", "Path to git repository")
	ref := fs.String("ref", "HEAD", "Git ref or commit SHA")
	baseRef := fs.String("base", "", "Optional base ref for change categorization (e.g. origin/main)")
	subdir := fs.String("subdir", ".", "Optional subdirectory within repo for monorepo/nested checks")
	checksCSV := fs.String("checks", "shellcheck,gitleaks,semgrep", "Comma-separated checks to hash")
	imageDigest := fs.String("image-digest", "", "Pinned check image digest (e.g. sha256:...)")
	shellcheckSev := fs.String("shellcheck-severity", defaultShellcheckSeverity, "ShellCheck severity level")
	gitleaksDepth := fs.Int("gitleaks-depth", defaultGitleaksDepth, "GitLeaks commit depth")
	semgrepCfg := fs.String("semgrep-config", defaultSemgrepConfig, "Semgrep config")
	githubOutput := fs.Bool("github-output", false, "Emit key=value lines suitable for GITHUB_OUTPUT")
	if err := fs.Parse(args); err != nil {
		return err
	}

	checks := splitCSV(*checksCSV)
	results := make(map[string]*hasher.InputHashResult, len(checks))
	for _, c := range checks {
		cfg := checkConfig(c, *subdir, *shellcheckSev, *gitleaksDepth, *semgrepCfg)
		res, err := hasher.ComputeInputHash(ctx, hasher.InputHashOptions{
			RepoDir:     *repoDir,
			Ref:         *ref,
			Check:       c,
			ImageDigest: *imageDigest,
			Config:      cfg,
		})
		if err != nil {
			return err
		}
		results[c] = res
	}

	var cats *hasher.ChangeCategories
	if *baseRef != "" {
		changed, err := hasher.ChangedFiles(ctx, *repoDir, *baseRef, *ref)
		if err != nil {
			return err
		}
		c := hasher.CategorizeFiles(changed)
		cats = &c
	}

	if *githubOutput {
		for _, c := range checks {
			key := strings.ReplaceAll(c, "-", "_")
			fmt.Printf("input_hash_%s=%s\n", key, results[c].InputHash)
		}
		if cats != nil {
			fmt.Printf("deps_changed=%t\n", cats.DepsChanged)
			fmt.Printf("source_changed=%t\n", cats.SourceChanged)
			fmt.Printf("config_changed=%t\n", cats.ConfigChanged)
			fmt.Printf("docs_only=%t\n", cats.DocsOnly)
		}
		return nil
	}

	out := struct {
		Repo       string                             `json:"repo"`
		Categories *hasher.ChangeCategories           `json:"categories,omitempty"`
		Checks     map[string]*hasher.InputHashResult `json:"checks"`
	}{
		Repo:       worktree.DetectRepoSlug(ctx, *repoDir),
		Categories: cats,
		Checks:     results,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	repoDir := fs.String("repo", ".", "Path to git repository")
	ref := fs.String("ref", "HEAD", "Git ref or commit SHA to test in a detached worktree")
	subdir := fs.String("subdir", ".", "Optional subdirectory within repo (e.g. mcp-facade)")
	checksCSV := fs.String("checks", "shellcheck,gitleaks", "Comma-separated checks to run")
	image := fs.String("image", "oui-check-generic:local", "Check container image (name:tag or name@sha256:...)")
	rtPref := fs.String("runtime", "auto", "Container runtime: auto, docker, container, podman")
	storeURI := fs.String("store", "", "Attestation store URI (oci://ghcr.io/... or file:///path; default ~/.cache/oui-check/attestations)")
	signingKey := fs.String("signing-key", os.Getenv("OUI_CHECK_SIGNING_KEY"), "Path to OpenSSH private key for signing attestations")
	principal := fs.String("principal", defaultPrincipal(), "Signer principal name (defaults to hostname)")
	allowedSigners := fs.String("allowed-signers", os.Getenv("OUI_CHECK_ALLOWED_SIGNERS"), "Path to allowed_signers file for verifying cached attestations")
	force := fs.Bool("force", false, "Bypass attestation cache and always execute checks")
	refType := fs.String("ref-type", os.Getenv("GITHUB_REF_TYPE"), "Git ref type (branch or tag; tag disables short-circuiting)")
	requireSLSA := fs.Bool("require-slsa", false, "Enforce SLSA mode (forbids short-circuiting from cached attestations)")
	shellcheckSev := fs.String("shellcheck-severity", defaultShellcheckSeverity, "ShellCheck severity level")
	gitleaksDepth := fs.Int("gitleaks-depth", defaultGitleaksDepth, "GitLeaks commit depth")
	semgrepCfg := fs.String("semgrep-config", defaultSemgrepConfig, "Semgrep config")
	goTestFlags := fs.String("go-test-flags", "-race -count=1", "Flags passed to go test")
	auditLevel := fs.String("audit-level", "moderate", "Node audit severity threshold (moderate, high, critical)")
	auditCfg := fs.String("audit-config", "", "Optional path to audit-ci.jsonc")
	outdatedTarget := fs.String("outdated-target", "latest", "Node outdated target (latest, minor, patch)")
	ignoredOutdated := fs.String("ignored-outdated", "", "Comma-separated package names to ignore in outdated check")
	useBun := fs.Bool("use-bun", false, "Use bun audit instead of audit-ci")
	allowedLicenses := fs.String("allowed-licenses", "", "Regex of allowed Python licenses")
	if err := fs.Parse(args); err != nil {
		return err
	}

	checks := splitCSV(*checksCSV)
	if len(checks) == 0 {
		return fmt.Errorf("at least one check must be specified")
	}

	rtKind, err := runtime.Detect(*rtPref)
	if err != nil {
		return err
	}
	imageDigest, err := runtime.ResolveImageDigest(ctx, rtKind, *image)
	if err != nil {
		return err
	}

	st, err := store.Open(*storeURI)
	if err != nil {
		return err
	}

	repoSlug := worktree.DetectRepoSlug(ctx, *repoDir)

	type checkPlan struct {
		name      string
		hashRes   *hasher.InputHashResult
		cached    bool
		cachedBy  string
		cacheNote string
	}

	plans := make([]*checkPlan, 0, len(checks))
	var toRun []*checkPlan

	for _, c := range checks {
		cfg := checkConfig(c, *subdir, *shellcheckSev, *gitleaksDepth, *semgrepCfg)
		hres, err := hasher.ComputeInputHash(ctx, hasher.InputHashOptions{
			RepoDir:     *repoDir,
			Ref:         *ref,
			Check:       c,
			ImageDigest: imageDigest,
			Config:      cfg,
		})
		if err != nil {
			return err
		}
		p := &checkPlan{name: c, hashRes: hres}

		if !*force && *allowedSigners != "" && !*requireSLSA && !strings.EqualFold(*refType, "tag") {
			key := store.Key{Repo: repoSlug, Check: c, InputHash: hres.InputHash}
			env, err := st.Get(ctx, key)
			if err == nil {
				verr := attest.Verify(ctx, env, attest.VerifyOptions{
					AllowedSignersPath:  *allowedSigners,
					Repo:                repoSlug,
					Check:               c,
					InputHash:           hres.InputHash,
					ExpectedImageDigest: imageDigest,
					MaxAge:              hasher.DefaultMaxAge(c),
					RefType:             *refType,
					RequireSLSA:         *requireSLSA,
				})
				if verr == nil {
					p.cached = true
					p.cachedBy = env.SignerPrincipal
					p.cacheNote = env.Payload.CreatedAt
				} else {
					fmt.Fprintf(os.Stderr, "[cache-invalid] %s: %v (will re-run)\n", c, verr)
				}
			} else if !errors.Is(err, store.ErrNotFound) {
				fmt.Fprintf(os.Stderr, "[cache-warn] %s: %v (will re-run)\n", c, err)
			}
		}

		plans = append(plans, p)
		if !p.cached {
			toRun = append(toRun, p)
		}
	}

	fmt.Printf("oui-check run  repo=%s  ref=%s  runtime=%s  image=%s (%s)  store=%s\n",
		repoSlug, short(plans[0].hashRes.CommitSHA), rtKind, *image, short(imageDigest), st.Describe())

	for _, p := range plans {
		if p.cached {
			fmt.Printf("  [CACHED] %-16s input=%s  signer=%s  at=%s\n",
				p.name, short(p.hashRes.InputHash), p.cachedBy, p.cacheNote)
		}
	}

	if len(toRun) == 0 {
		fmt.Println("All checks satisfied by verified attestations.")
		return nil
	}

	wt, err := worktree.Create(ctx, *repoDir, plans[0].hashRes.CommitSHA)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := wt.Cleanup(); cerr != nil {
			fmt.Fprintf(os.Stderr, "warning: cleanup worktree %s: %v\n", wt.Path, cerr)
		}
	}()

	var failed []string
	var passEnv []string
	if os.Getenv("NODE_AUTH_TOKEN") != "" {
		passEnv = append(passEnv, "NODE_AUTH_TOKEN")
	}
	for _, p := range toRun {
		fmt.Printf("  [RUN]    %-16s input=%s  worktree=%s\n", p.name, short(p.hashRes.InputHash), wt.Path)
		start := time.Now()
		cmdArgs := buildExecCommand(p.name, wt.Path, *subdir, wt.GitCommonDir, *shellcheckSev, *gitleaksDepth, *semgrepCfg, *goTestFlags, *auditLevel, *auditCfg, *outdatedTarget, *ignoredOutdated, *useBun, *allowedLicenses)
		runErr := runtime.Run(ctx, rtKind, runtime.RunSpec{
			Image:        *image,
			WorktreeDir:  wt.Path,
			GitCommonDir: wt.GitCommonDir,
			ReadOnlyWork: true,
			CacheVolumes: defaultCacheVolumes(p.name),
			Env:          passEnv,
			Command:      cmdArgs,
			Stdout:       os.Stdout,
			Stderr:       os.Stderr,
		})
		dur := time.Since(start)
		if runErr != nil {
			fmt.Printf("  [FAIL]   %-16s (%s)\n", p.name, dur.Round(time.Millisecond))
			failed = append(failed, p.name)
			continue
		}
		fmt.Printf("  [PASS]   %-16s (%s)\n", p.name, dur.Round(time.Millisecond))

		if *signingKey != "" {
			payload := attest.Payload{
				Schema:      attest.SchemaVersion,
				Repo:        repoSlug,
				Check:       p.name,
				CommitSHA:   p.hashRes.CommitSHA,
				TreeSHA:     p.hashRes.TreeSHA,
				InputHash:   p.hashRes.InputHash,
				ImageDigest: imageDigest,
				Status:      "pass",
				DurationMS:  dur.Milliseconds(),
				Runner:      fmt.Sprintf("%s/%s", *principal, rtKind),
				TimeBucket:  p.hashRes.TimeBucket,
				CreatedAt:   time.Now().UTC().Format(time.RFC3339),
			}
			env, serr := attest.Sign(ctx, payload, *signingKey, *principal)
			if serr != nil {
				return fmt.Errorf("sign attestation for %s: %w", p.name, serr)
			}
			key := store.Key{Repo: repoSlug, Check: p.name, InputHash: p.hashRes.InputHash}
			if perr := st.Put(ctx, key, env); perr != nil {
				return fmt.Errorf("store attestation for %s: %w", p.name, perr)
			}
			fmt.Printf("  [ATTEST] %-16s tag=%s  signer=%s\n", p.name, store.TagForKey(key), *principal)
		}
	}

	if len(failed) > 0 {
		return fmt.Errorf("checks failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

func cmdVerify(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	repoDir := fs.String("repo", ".", "Path to git repository")
	repoSlugOverride := fs.String("repo-slug", "", "Override repository slug (owner/repo)")
	ref := fs.String("ref", "HEAD", "Git ref or commit SHA")
	subdir := fs.String("subdir", ".", "Optional subdirectory within repo")
	check := fs.String("check", "", "Check name to verify (required)")
	imageDigest := fs.String("image-digest", "", "Expected pinned check image digest (sha256:...)")
	storeURI := fs.String("store", "", "Attestation store URI (oci://... or file://...)")
	allowedSigners := fs.String("allowed-signers", os.Getenv("OUI_CHECK_ALLOWED_SIGNERS"), "Path to allowed_signers file (required)")
	maxAge := fs.Duration("max-age", 0, "Maximum attestation age (defaults to check policy: 24h for vuln/outdated, 0 otherwise)")
	refType := fs.String("ref-type", os.Getenv("GITHUB_REF_TYPE"), "Git ref type (branch or tag; tag always refuses short-circuit)")
	requireSLSA := fs.Bool("require-slsa", false, "Enforce SLSA release boundary (always refuses short-circuit)")
	shellcheckSev := fs.String("shellcheck-severity", defaultShellcheckSeverity, "ShellCheck severity level")
	gitleaksDepth := fs.Int("gitleaks-depth", defaultGitleaksDepth, "GitLeaks commit depth")
	semgrepCfg := fs.String("semgrep-config", defaultSemgrepConfig, "Semgrep config")
	githubOutput := fs.Bool("github-output", false, "Emit cached=true|false lines for GITHUB_OUTPUT")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *check == "" {
		return fmt.Errorf("--check is required")
	}

	if *requireSLSA || strings.EqualFold(*refType, "tag") {
		if *githubOutput {
			fmt.Println("cached=false")
			fmt.Println("reason=slsa_tag_release")
		}
		return attest.ErrSLSATagDisallowed
	}

	repoSlug := *repoSlugOverride
	if repoSlug == "" {
		repoSlug = worktree.DetectRepoSlug(ctx, *repoDir)
	}

	cfg := checkConfig(*check, *subdir, *shellcheckSev, *gitleaksDepth, *semgrepCfg)
	hres, err := hasher.ComputeInputHash(ctx, hasher.InputHashOptions{
		RepoDir:     *repoDir,
		Ref:         *ref,
		Check:       *check,
		ImageDigest: *imageDigest,
		Config:      cfg,
	})
	if err != nil {
		return err
	}

	st, err := store.Open(*storeURI)
	if err != nil {
		return err
	}

	key := store.Key{Repo: repoSlug, Check: *check, InputHash: hres.InputHash}
	env, err := st.Get(ctx, key)
	if err != nil {
		if *githubOutput {
			fmt.Println("cached=false")
			fmt.Printf("input_hash=%s\n", hres.InputHash)
		}
		return fmt.Errorf("fetch attestation %s from %s: %w", store.TagForKey(key), st.Describe(), err)
	}

	effectiveMaxAge := *maxAge
	if effectiveMaxAge == 0 {
		effectiveMaxAge = hasher.DefaultMaxAge(*check)
	}

	if err := attest.Verify(ctx, env, attest.VerifyOptions{
		AllowedSignersPath:  *allowedSigners,
		Repo:                repoSlug,
		Check:               *check,
		InputHash:           hres.InputHash,
		ExpectedImageDigest: *imageDigest,
		MaxAge:              effectiveMaxAge,
		RefType:             *refType,
		RequireSLSA:         *requireSLSA,
	}); err != nil {
		if *githubOutput {
			fmt.Println("cached=false")
			fmt.Printf("input_hash=%s\n", hres.InputHash)
		}
		return err
	}

	if *githubOutput {
		fmt.Println("cached=true")
		fmt.Printf("input_hash=%s\n", hres.InputHash)
		fmt.Printf("signer=%s\n", env.SignerPrincipal)
		fmt.Printf("created_at=%s\n", env.Payload.CreatedAt)
		return nil
	}

	fmt.Printf("VERIFIED  repo=%s  check=%s  input=%s  signer=%s  created_at=%s\n",
		repoSlug, *check, short(hres.InputHash), env.SignerPrincipal, env.Payload.CreatedAt)
	return nil
}

func cmdExec(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: oui-check exec <check> [flags]")
	}
	check := args[0]
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	workDir := fs.String("workdir", ".", "Repository working directory")
	subdir := fs.String("subdir", ".", "Subdirectory within repository")
	gitCommonDir := fs.String("git-common-dir", "", "Shared .git common directory (for detached worktrees)")
	shellcheckSev := fs.String("shellcheck-severity", defaultShellcheckSeverity, "ShellCheck severity level")
	gitleaksDepth := fs.Int("gitleaks-depth", defaultGitleaksDepth, "GitLeaks commit depth")
	semgrepCfg := fs.String("semgrep-config", defaultSemgrepConfig, "Semgrep config")
	goTestFlags := fs.String("go-test-flags", "-race -count=1", "Flags passed to go test")
	auditLevel := fs.String("audit-level", "moderate", "Node audit severity threshold")
	auditCfg := fs.String("audit-config", "", "Path to audit-ci.jsonc")
	outdatedTarget := fs.String("outdated-target", "latest", "Node outdated target")
	ignoredOutdated := fs.String("ignored-outdated", "", "Ignored outdated packages")
	outdatedCooldown := fs.Int("outdated-cooldown-days", 0, "Grace period in days before a newer release counts as outdated (0 = off)")
	useBun := fs.Bool("use-bun", false, "Use bun audit")
	allowedLicenses := fs.String("allowed-licenses", "", "Allowed Python licenses regex")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	return executor.Run(ctx, check, executor.Options{
		WorkDir:              *workDir,
		SubDir:               *subdir,
		GitCommonDir:         *gitCommonDir,
		ShellcheckSeverity:   *shellcheckSev,
		GitleaksDepth:        *gitleaksDepth,
		SemgrepConfig:        *semgrepCfg,
		GoTestFlags:          *goTestFlags,
		AuditLevel:           *auditLevel,
		AuditConfigPath:      *auditCfg,
		OutdatedTarget:       *outdatedTarget,
		IgnoredOutdated:      *ignoredOutdated,
		OutdatedCooldownDays: *outdatedCooldown,
		UseBun:               *useBun,
		AllowedLicenses:      *allowedLicenses,
		Stdout:               os.Stdout,
		Stderr:               os.Stderr,
	})
}

func cmdKeygen(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	out := fs.String("out", "", "Output path for private Ed25519 key (required)")
	principal := fs.String("principal", defaultPrincipal(), "Signer principal name (e.g. standsure)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required (e.g. ~/.config/oui-check/signing_key or /etc/oui-check/signing_key)")
	}
	pub, line, err := attest.Keygen(ctx, *out, *principal)
	if err != nil {
		return err
	}
	fmt.Printf("Generated signing key: %s (0600)\n", *out)
	fmt.Printf("Public key:\n  %s\n\n", pub)
	fmt.Printf("Add this line to allowed_signers:\n  %s\n", line)
	return nil
}

func cmdDoctor(ctx context.Context, _ []string) error {
	fmt.Printf("oui-check %s doctor\n\n", version)
	fmt.Println("Container runtimes:")
	for _, rt := range []string{"docker", "container", "podman"} {
		if p, err := exec.LookPath(rt); err == nil {
			fmt.Printf("  [ok]   %-10s %s\n", rt, p)
		} else {
			fmt.Printf("  [miss] %-10s not found\n", rt)
		}
	}
	fmt.Println("\nTooling:")
	for _, bin := range []string{"git", "ssh-keygen", "oras", "cosign", "gh"} {
		if p, err := exec.LookPath(bin); err == nil {
			fmt.Printf("  [ok]   %-10s %s\n", bin, p)
		} else {
			fmt.Printf("  [miss] %-10s not found\n", bin)
		}
	}
	if _, err := exec.LookPath("gh"); err == nil {
		out, _ := exec.CommandContext(ctx, "gh", "auth", "status").CombinedOutput()
		text := string(out)
		fmt.Println("\nGitHub CLI auth:")
		if strings.Contains(text, "write:packages") {
			fmt.Println("  [ok]   gh token has write:packages scope (ready for GHCR attestation push)")
		} else if strings.Contains(text, "Logged in") {
			fmt.Println("  [note] gh is logged in, but token lacks write:packages scope.")
			fmt.Println("         For GHCR push run: gh auth refresh -s write:packages && gh auth token | oras login ghcr.io -u <user> --password-stdin")
		} else {
			fmt.Println("  [warn] gh is not authenticated")
		}
	}
	return nil
}

func buildExecCommand(check, workDir, subdir, gitCommonDir, shellcheckSev string, gitleaksDepth int, semgrepCfg, goTestFlags, auditLevel, auditCfg, outdatedTarget, ignoredOutdated string, useBun bool, allowedLicenses string) []string {
	cmd := []string{
		"exec", check,
		"--workdir", workDir,
		"--subdir", subdir,
		"--shellcheck-severity", shellcheckSev,
		"--gitleaks-depth", fmt.Sprintf("%d", gitleaksDepth),
		"--semgrep-config", semgrepCfg,
		"--go-test-flags", goTestFlags,
		"--audit-level", auditLevel,
		"--outdated-target", outdatedTarget,
	}
	if auditCfg != "" {
		cmd = append(cmd, "--audit-config", auditCfg)
	}
	if ignoredOutdated != "" {
		cmd = append(cmd, "--ignored-outdated", ignoredOutdated)
	}
	if useBun {
		cmd = append(cmd, "--use-bun")
	}
	if allowedLicenses != "" {
		cmd = append(cmd, "--allowed-licenses", allowedLicenses)
	}
	if gitCommonDir != "" {
		cmd = append(cmd, "--git-common-dir", gitCommonDir)
	}
	return cmd
}

func defaultCacheVolumes(check string) []runtime.CacheMount {
	switch check {
	case hasher.CheckSemgrep:
		return []runtime.CacheMount{{VolumeName: "oui-check-cache-semgrep", TargetPath: "/root/.semgrep"}}
	case hasher.CheckGoTest, hasher.CheckGoLint, hasher.CheckGoVuln, hasher.CheckGoFmt:
		return []runtime.CacheMount{
			{VolumeName: "oui-check-cache-go-mod", TargetPath: "/cache/go/mod"},
			{VolumeName: "oui-check-cache-go-build", TargetPath: "/cache/go/build"},
			{VolumeName: "oui-check-cache-golangci", TargetPath: "/cache/golangci-lint"},
		}
	case hasher.CheckNodeAudit, hasher.CheckNodeOutdated:
		return []runtime.CacheMount{
			{VolumeName: "oui-check-cache-npm", TargetPath: "/cache/npm"},
			{VolumeName: "oui-check-cache-bun", TargetPath: "/cache/bun"},
			{VolumeName: "oui-check-cache-node-work", TargetPath: "/cache/node-work"},
		}
	case hasher.CheckPythonAudit, hasher.CheckPythonOutdated, hasher.CheckPythonLicenses:
		return []runtime.CacheMount{
			{VolumeName: "oui-check-cache-uv", TargetPath: "/cache/uv"},
			{VolumeName: "oui-check-cache-uv-venv", TargetPath: "/cache/uv-venv"},
		}
	case hasher.CheckBuildAndTest, hasher.CheckLint, hasher.CheckVulnerabilities, hasher.CheckOutdated, hasher.CheckLicenses:
		return []runtime.CacheMount{
			{VolumeName: "oui-check-cache-go-mod", TargetPath: "/cache/go/mod"},
			{VolumeName: "oui-check-cache-go-build", TargetPath: "/cache/go/build"},
			{VolumeName: "oui-check-cache-golangci", TargetPath: "/cache/golangci-lint"},
			{VolumeName: "oui-check-cache-npm", TargetPath: "/cache/npm"},
			{VolumeName: "oui-check-cache-bun", TargetPath: "/cache/bun"},
			{VolumeName: "oui-check-cache-node-work", TargetPath: "/cache/node-work"},
			{VolumeName: "oui-check-cache-uv", TargetPath: "/cache/uv"},
			{VolumeName: "oui-check-cache-uv-venv", TargetPath: "/cache/uv-venv"},
		}
	default:
		return nil
	}
}

func checkConfig(check, subdir, shellcheckSev string, gitleaksDepth int, semgrepCfg string) map[string]string {
	cfg := map[string]string{}
	if subdir != "" && subdir != "." {
		cfg["subdir"] = subdir
	}
	switch check {
	case hasher.CheckShellcheck:
		cfg["severity"] = shellcheckSev
	case hasher.CheckGitleaks:
		cfg["depth"] = fmt.Sprintf("%d", gitleaksDepth)
	case hasher.CheckSemgrep:
		cfg["config"] = semgrepCfg
	}
	if len(cfg) == 0 {
		return nil
	}
	return cfg
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func defaultPrincipal() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "local"
	}
	return strings.Split(h, ".")[0]
}

func short(s string) string {
	s = strings.TrimPrefix(s, "sha256:")
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
