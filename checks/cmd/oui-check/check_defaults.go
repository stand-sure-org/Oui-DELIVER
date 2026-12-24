package main

// Check option defaults shared by hash, run, verify, exec and attest. They
// feed checkConfig and so the input hash: if one command's default drifted,
// its attestations would stop matching the others' and nothing would skip.
const (
	defaultShellcheckSeverity = "warning"
	defaultGitleaksDepth      = 10
	defaultSemgrepConfig      = "auto"

	defaultGoTestFlags          = "-race -count=1"
	defaultAuditLevel           = "moderate"
	defaultOutdatedTarget       = "latest"
	defaultOutdatedCooldownDays = 0
)
