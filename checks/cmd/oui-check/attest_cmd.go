package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/attest"
	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/hasher"
	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/store"
	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/worktree"
)

var (
	fullSHA      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	pinnedDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// cmdAttest signs and stores pass attestations for checks that already ran
// and passed somewhere else, for example in earlier containers of the same
// Kubernetes Job. It never runs a check and needs no container runtime.
//
// The caller is the trust boundary: it must only invoke attest after every
// listed check has passed against exactly --expect-sha. The input hash is
// computed from the committed git tree at that SHA, never from working-tree
// files, which check code may have modified.
func cmdAttest(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("attest", flag.ContinueOnError)
	repoDir := fs.String("repo", ".", "Path to git repository")
	repoSlugOverride := fs.String("repo-slug", "", "Override repository slug (owner/repo)")
	ref := fs.String("ref", "HEAD", "Git ref that must resolve to --expect-sha")
	expectSHA := fs.String("expect-sha", "", "Full 40-character commit SHA the checks ran against (required)")
	subdir := fs.String("subdir", ".", "Optional subdirectory within repo")
	checksCSV := fs.String("checks", "", "Comma-separated checks that passed (required)")
	imageDigest := fs.String("image-digest", "", "Digest of the check image the checks ran in, sha256:<64 hex> (required)")
	storeURI := fs.String("store", "", "Attestation store URI (oci://... or file://...)")
	signingKey := fs.String("signing-key", os.Getenv("OUI_CHECK_SIGNING_KEY"), "Path to OpenSSH private key (required; defaults to $OUI_CHECK_SIGNING_KEY)")
	principal := fs.String("principal", defaultPrincipal(), "Signer principal name")
	runner := fs.String("runner", "", "Runner description recorded in the payload (defaults to <principal>/attest)")
	durationMS := fs.Int64("duration-ms", 0, "Optional duration of the checks, recorded in the payload")
	shellcheckSev := fs.String("shellcheck-severity", defaultShellcheckSeverity, "ShellCheck severity level (must match the run)")
	gitleaksDepth := fs.Int("gitleaks-depth", defaultGitleaksDepth, "GitLeaks commit depth (must match the run)")
	semgrepCfg := fs.String("semgrep-config", defaultSemgrepConfig, "Semgrep config (must match the run)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	checks := splitCSV(*checksCSV)
	if len(checks) == 0 {
		return fmt.Errorf("--checks is required")
	}
	for _, c := range checks {
		if !slices.Contains(hasher.AllChecks, c) {
			return fmt.Errorf("unknown check %q (known: %s)", c, strings.Join(hasher.AllChecks, ", "))
		}
	}
	want := strings.ToLower(strings.TrimSpace(*expectSHA))
	if !fullSHA.MatchString(want) {
		return fmt.Errorf("--expect-sha must be a full 40-character commit SHA, got %q", *expectSHA)
	}
	if !pinnedDigest.MatchString(*imageDigest) {
		return fmt.Errorf("--image-digest must be sha256:<64 hex>, got %q", *imageDigest)
	}
	if *signingKey == "" {
		return fmt.Errorf("--signing-key is required")
	}

	commitSHA, _, err := hasher.ResolveCommit(ctx, *repoDir, *ref)
	if err != nil {
		return err
	}
	if strings.ToLower(commitSHA) != want {
		return fmt.Errorf("--ref %s resolves to %s, not --expect-sha %s; refusing to attest", *ref, commitSHA, want)
	}

	repoSlug := *repoSlugOverride
	if repoSlug == "" {
		repoSlug = worktree.DetectRepoSlug(ctx, *repoDir)
	}
	runnerDesc := *runner
	if runnerDesc == "" {
		runnerDesc = *principal + "/attest"
	}

	st, err := store.Open(*storeURI)
	if err != nil {
		return err
	}

	// Hash and sign every check before storing any, so a failure partway
	// leaves nothing behind.
	type signed struct {
		key  store.Key
		env  *attest.Envelope
		hres *hasher.InputHashResult
	}
	var all []signed
	for _, c := range checks {
		hres, err := hasher.ComputeInputHash(ctx, hasher.InputHashOptions{
			RepoDir:     *repoDir,
			Ref:         want,
			Check:       c,
			ImageDigest: *imageDigest,
			Config:      checkConfig(c, *subdir, *shellcheckSev, *gitleaksDepth, *semgrepCfg),
		})
		if err != nil {
			return err
		}
		payload := attest.Payload{
			Schema:      attest.SchemaVersion,
			Repo:        repoSlug,
			Check:       c,
			CommitSHA:   hres.CommitSHA,
			TreeSHA:     hres.TreeSHA,
			InputHash:   hres.InputHash,
			ImageDigest: *imageDigest,
			Status:      "pass",
			DurationMS:  *durationMS,
			Runner:      runnerDesc,
			TimeBucket:  hres.TimeBucket,
			CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		}
		env, err := attest.Sign(ctx, payload, *signingKey, *principal)
		if err != nil {
			return fmt.Errorf("sign attestation for %s: %w", c, err)
		}
		all = append(all, signed{key: store.Key{Repo: repoSlug, Check: c, InputHash: hres.InputHash}, env: env, hres: hres})
	}
	for _, s := range all {
		if err := st.Put(ctx, s.key, s.env); err != nil {
			return fmt.Errorf("store attestation for %s: %w", s.key.Check, err)
		}
		fmt.Printf("  [ATTEST] %-16s commit=%s input=%s tag=%s signer=%s\n",
			s.key.Check, short(s.hres.CommitSHA), short(s.hres.InputHash), store.TagForKey(s.key), *principal)
	}
	return nil
}
