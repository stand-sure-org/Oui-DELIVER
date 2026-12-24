package main

import (
	"context"
	"flag"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/hasher"
)

func defaultCheckOptions(t *testing.T) checkOptions {
	t.Helper()
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	o := registerCheckOptions(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	return *o
}

// Every option that changes what a check does must change that check's
// input hash. Otherwise a PR that makes a check stricter reuses the
// attestation from a looser run and skips a check it should fail.
func TestCheckConfigCoversExecOptions(t *testing.T) {
	mutations := map[string]func(*checkOptions){
		"go-test-flags":    func(o *checkOptions) { o.GoTestFlags = "-count=1" },
		"audit-level":      func(o *checkOptions) { o.AuditLevel = "low" },
		"audit-config":     func(o *checkOptions) { o.AuditConfig = ".github/audit-ci.jsonc" },
		"use-bun":          func(o *checkOptions) { o.UseBun = true },
		"outdated-target":  func(o *checkOptions) { o.OutdatedTarget = "minor" },
		"ignored-outdated": func(o *checkOptions) { o.IgnoredOutdated = "left-pad" },
		"cooldown":         func(o *checkOptions) { o.OutdatedCooldownDays = 7 },
		"allowed-licenses": func(o *checkOptions) { o.AllowedLicenses = "^MIT$" },
		"shellcheck-sev":   func(o *checkOptions) { o.ShellcheckSeverity = "error" },
		"gitleaks-depth":   func(o *checkOptions) { o.GitleaksDepth = 50 },
		"semgrep-config":   func(o *checkOptions) { o.SemgrepConfig = "p/ci" },
	}
	// Which checks each option must reach. Composite checks dispatch to the
	// same runners, so they carry the same options.
	affects := map[string][]string{
		"go-test-flags":    {hasher.CheckGoTest, hasher.CheckBuildAndTest},
		"audit-level":      {hasher.CheckNodeAudit, hasher.CheckVulnerabilities},
		"audit-config":     {hasher.CheckNodeAudit, hasher.CheckVulnerabilities},
		"use-bun":          {hasher.CheckNodeAudit, hasher.CheckVulnerabilities},
		"outdated-target":  {hasher.CheckNodeOutdated, hasher.CheckOutdated},
		"ignored-outdated": {hasher.CheckNodeOutdated, hasher.CheckOutdated},
		"cooldown":         {hasher.CheckNodeOutdated, hasher.CheckOutdated},
		"allowed-licenses": {hasher.CheckPythonLicenses, hasher.CheckLicenses},
		"shellcheck-sev":   {hasher.CheckShellcheck},
		"gitleaks-depth":   {hasher.CheckGitleaks},
		"semgrep-config":   {hasher.CheckSemgrep},
	}

	base := defaultCheckOptions(t)
	for name, mutate := range mutations {
		changed := base
		mutate(&changed)
		for _, check := range hasher.AllChecks {
			before := checkConfig(check, ".", base)
			after := checkConfig(check, ".", changed)
			differs := !maps.Equal(before, after)
			want := slices.Contains(affects[name], check)
			if differs != want {
				t.Errorf("option %s, check %s: config changed=%t, want %t (before %v, after %v)",
					name, check, differs, want, before, after)
			}
		}
	}
}

// Defaults are written out, not left implicit, so an old attestation whose
// config was {} never matches a run with explicit options.
func TestCheckConfigRecordsDefaults(t *testing.T) {
	o := defaultCheckOptions(t)
	if cfg := checkConfig(hasher.CheckGoTest, ".", o); cfg["go_test_flags"] != "-race -count=1" {
		t.Fatalf("go-test config %v lacks the default flags", cfg)
	}
	if cfg := checkConfig(hasher.CheckNodeOutdated, ".", o); cfg["outdated_cooldown_days"] != "0" {
		t.Fatalf("node-outdated config %v lacks the default cooldown", cfg)
	}
}

func TestCheckConfigNormalizesSpelling(t *testing.T) {
	a, b := defaultCheckOptions(t), defaultCheckOptions(t)
	a.GoTestFlags, b.GoTestFlags = "-race  -count=1 ", "-race -count=1"
	a.AuditConfig, b.AuditConfig = "./.github/audit-ci.jsonc", ".github/audit-ci.jsonc"
	a.IgnoredOutdated, b.IgnoredOutdated = " left-pad, is-odd ", "left-pad,is-odd"
	for _, check := range hasher.AllChecks {
		if ca, cb := checkConfig(check, ".", a), checkConfig(check, ".", b); !maps.Equal(ca, cb) {
			t.Errorf("check %s: %v vs %v", check, ca, cb)
		}
	}
	if pa, pb := extraPaths(hasher.CheckNodeAudit, a), extraPaths(hasher.CheckNodeAudit, b); !slices.Equal(pa, pb) {
		t.Errorf("extra paths %v vs %v", pa, pb)
	}
}

func TestExtraPathsOnlyForAuditChecks(t *testing.T) {
	o := defaultCheckOptions(t)
	o.AuditConfig = ".github/my-audit.json"
	for _, check := range hasher.AllChecks {
		got := extraPaths(check, o)
		want := check == hasher.CheckNodeAudit || check == hasher.CheckVulnerabilities
		if (len(got) > 0) != want {
			t.Errorf("check %s: extra paths %v", check, got)
		}
	}
	o.AuditConfig = ""
	if got := extraPaths(hasher.CheckNodeAudit, o); len(got) != 0 {
		t.Errorf("no audit config: extra paths %v", got)
	}
}

// run must pass every hashed option on to exec, or it would attest an option
// the check never applied.
func TestBuildExecCommandPassesCooldown(t *testing.T) {
	o := defaultCheckOptions(t)
	o.OutdatedCooldownDays = 7
	cmd := buildExecCommand(hasher.CheckNodeOutdated, "/w", ".", "", o)
	joined := strings.Join(cmd, " ")
	if !strings.Contains(joined, "--outdated-cooldown-days 7") {
		t.Fatalf("exec command lacks cooldown: %v", cmd)
	}
}

// Attest with non-default options, then verify: the same options pass and a
// changed option misses.
func TestAttestVerifyHonorsExecOptions(t *testing.T) {
	f := newAttestFixture(t)
	attestArgs := replaceArg(f.attestArgs("--go-test-flags", "-count=1"), "--checks", hasher.CheckGoTest)
	if err := cmdAttest(context.Background(), attestArgs); err != nil {
		t.Fatalf("attest: %v", err)
	}
	verify := func(extra ...string) error {
		args := []string{
			"--repo", f.repo,
			"--repo-slug", "acme/demo",
			"--check", hasher.CheckGoTest,
			"--image-digest", testImageDigest,
			"--store", f.store,
			"--allowed-signers", f.signers,
		}
		return cmdVerify(context.Background(), append(args, extra...))
	}
	if err := verify("--go-test-flags", "-count=1"); err != nil {
		t.Fatalf("verify with the attested flags: %v", err)
	}
	if err := verify(); err == nil {
		t.Fatal("verify with default flags reused an attestation made with -count=1")
	}
}

// The audit config named by --audit-config is hashed even when its file name
// would not match the node-audit filter.
func TestAttestVerifyHashesCustomAuditConfig(t *testing.T) {
	f := newAttestFixture(t)
	cfgPath := filepath.Join(f.repo, ".github", "my-audit.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"moderate":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f.commitAll(t, "add audit config")

	attestArgs := replaceArg(f.attestArgs("--audit-config", "./.github/my-audit.json"), "--checks", hasher.CheckNodeAudit)
	attestArgs = replaceArg(attestArgs, "--expect-sha", f.sha)
	if err := cmdAttest(context.Background(), attestArgs); err != nil {
		t.Fatalf("attest: %v", err)
	}
	verify := func() error {
		return cmdVerify(context.Background(), []string{
			"--repo", f.repo,
			"--repo-slug", "acme/demo",
			"--check", hasher.CheckNodeAudit,
			"--image-digest", testImageDigest,
			"--store", f.store,
			"--allowed-signers", f.signers,
			"--audit-config", ".github/my-audit.json",
		})
	}
	if err := verify(); err != nil {
		t.Fatalf("verify before edit: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"critical":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f.commitAll(t, "loosen audit config")
	if err := verify(); err == nil {
		t.Fatal("verify reused an attestation after the audit config changed")
	}
}

// commitAll commits the working tree and moves f.sha to the new commit.
func (f *attestFixture) commitAll(t *testing.T, msg string) {
	t.Helper()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = f.repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("add", "-A")
	git("commit", "-q", "-m", msg)
	f.sha = git("rev-parse", "HEAD")
}
