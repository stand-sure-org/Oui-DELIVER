package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/hasher"
)

// checkOptions are the flags that change what a check does. hash, run,
// verify, exec and attest all register them through registerCheckOptions,
// so their defaults cannot drift apart, and checkConfig binds each one to
// the input hash of the checks it affects.
type checkOptions struct {
	ShellcheckSeverity   string
	GitleaksDepth        int
	SemgrepConfig        string
	GoTestFlags          string
	AuditLevel           string
	AuditConfig          string
	OutdatedTarget       string
	IgnoredOutdated      string
	OutdatedCooldownDays int
	UseBun               bool
	AllowedLicenses      string
}

func registerCheckOptions(fs *flag.FlagSet) *checkOptions {
	o := &checkOptions{}
	fs.StringVar(&o.ShellcheckSeverity, "shellcheck-severity", defaultShellcheckSeverity, "ShellCheck severity level")
	fs.IntVar(&o.GitleaksDepth, "gitleaks-depth", defaultGitleaksDepth, "GitLeaks commit depth")
	fs.StringVar(&o.SemgrepConfig, "semgrep-config", defaultSemgrepConfig, "Semgrep config")
	fs.StringVar(&o.GoTestFlags, "go-test-flags", defaultGoTestFlags, "Flags passed to go test")
	fs.StringVar(&o.AuditLevel, "audit-level", defaultAuditLevel, "Node audit severity threshold (low, moderate, high, critical)")
	fs.StringVar(&o.AuditConfig, "audit-config", "", "Optional repo-relative path to an audit-ci config")
	fs.StringVar(&o.OutdatedTarget, "outdated-target", defaultOutdatedTarget, "Node outdated target (latest, minor, patch)")
	fs.StringVar(&o.IgnoredOutdated, "ignored-outdated", "", "Comma-separated package names to ignore in the outdated check")
	fs.IntVar(&o.OutdatedCooldownDays, "outdated-cooldown-days", defaultOutdatedCooldownDays, "Grace period in days before a newer release counts as outdated (0 = off)")
	fs.BoolVar(&o.UseBun, "use-bun", false, "Use bun audit instead of audit-ci")
	fs.StringVar(&o.AllowedLicenses, "allowed-licenses", "", "Regex of allowed Python licenses")
	return o
}

// checkConfig returns the options that affect check, in canonical form, for
// the input hash. Every relevant key is written even at its default value,
// so an attestation made before the key existed (config {}) never matches.
func checkConfig(check, subdir string, o checkOptions) map[string]string {
	cfg := map[string]string{}
	if subdir != "" && subdir != "." {
		cfg["subdir"] = subdir
	}
	switch check {
	case hasher.CheckShellcheck:
		cfg["severity"] = o.ShellcheckSeverity
	case hasher.CheckGitleaks:
		cfg["depth"] = fmt.Sprintf("%d", o.GitleaksDepth)
	case hasher.CheckSemgrep:
		cfg["config"] = o.SemgrepConfig
	case hasher.CheckGoTest, hasher.CheckBuildAndTest:
		cfg["go_test_flags"] = strings.Join(strings.Fields(o.GoTestFlags), " ")
	case hasher.CheckNodeAudit, hasher.CheckVulnerabilities:
		cfg["audit_level"] = strings.TrimSpace(o.AuditLevel)
		cfg["audit_config"] = hasher.CleanRepoPath(o.AuditConfig)
		cfg["use_bun"] = fmt.Sprintf("%t", o.UseBun)
	case hasher.CheckNodeOutdated, hasher.CheckOutdated:
		cfg["outdated_target"] = strings.TrimSpace(o.OutdatedTarget)
		cfg["ignored_outdated"] = strings.Join(splitCSV(o.IgnoredOutdated), ",")
		cfg["outdated_cooldown_days"] = fmt.Sprintf("%d", o.OutdatedCooldownDays)
	case hasher.CheckPythonLicenses, hasher.CheckLicenses:
		cfg["allowed_licenses"] = o.AllowedLicenses
	}
	if len(cfg) == 0 {
		return nil
	}
	return cfg
}

// extraPaths lists repo files a check reads that its per-check file filter
// may not match, so their content is hashed too.
func extraPaths(check string, o checkOptions) []string {
	switch check {
	case hasher.CheckNodeAudit, hasher.CheckVulnerabilities:
		if p := hasher.CleanRepoPath(o.AuditConfig); p != "" {
			return []string{p}
		}
	}
	return nil
}
