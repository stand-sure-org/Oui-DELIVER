package attest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSignAndVerifyLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	keyPath := filepath.Join(dir, "signing_key")
	_, allowedLine, err := Keygen(ctx, keyPath, "standsure")
	if err != nil {
		t.Fatalf("Keygen: %v", err)
	}
	allowedPath := filepath.Join(dir, "allowed_signers")
	if err := os.WriteFile(allowedPath, []byte(allowedLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	payload := Payload{
		Schema:      SchemaVersion,
		Repo:        "stand-sure-org/Oui-DELIVER",
		Check:       "shellcheck",
		CommitSHA:   "0123456789abcdef0123456789abcdef01234567",
		TreeSHA:     "fedcba9876543210fedcba9876543210fedcba98",
		InputHash:   "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
		ImageDigest: "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		Status:      "pass",
		DurationMS:  420,
		Runner:      "standsure/docker",
		CreatedAt:   now.Format(time.RFC3339),
	}

	env, err := Sign(ctx, payload, keyPath, "standsure")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	baseOpts := VerifyOptions{
		AllowedSignersPath:  allowedPath,
		Repo:                payload.Repo,
		Check:               payload.Check,
		InputHash:           payload.InputHash,
		ExpectedImageDigest: payload.ImageDigest,
		MaxAge:              24 * time.Hour,
		Now:                 now.Add(10 * time.Minute),
		RefType:             "branch",
	}

	if err := Verify(ctx, env, baseOpts); err != nil {
		t.Fatalf("expected valid verification, got: %v", err)
	}

	// 1. SLSA tag guardrail must reject even a cryptographically valid attestation.
	tagOpts := baseOpts
	tagOpts.RefType = "tag"
	if err := Verify(ctx, env, tagOpts); !errors.Is(err, ErrSLSATagDisallowed) {
		t.Fatalf("expected ErrSLSATagDisallowed for tag ref, got %v", err)
	}

	slsaOpts := baseOpts
	slsaOpts.RequireSLSA = true
	if err := Verify(ctx, env, slsaOpts); !errors.Is(err, ErrSLSATagDisallowed) {
		t.Fatalf("expected ErrSLSATagDisallowed for RequireSLSA, got %v", err)
	}

	// 2. Expired TTL must fail.
	expiredOpts := baseOpts
	expiredOpts.Now = now.Add(25 * time.Hour)
	if err := Verify(ctx, env, expiredOpts); err == nil {
		t.Fatalf("expected expired attestation to fail")
	}

	// 3. Mismatched image digest must fail.
	digestOpts := baseOpts
	digestOpts.ExpectedImageDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	if err := Verify(ctx, env, digestOpts); err == nil {
		t.Fatalf("expected mismatched image digest to fail")
	}

	// 4. Tampered payload must fail cryptographic verification.
	tampered := *env
	tampered.Payload.Status = "pass"
	tampered.PayloadCanonical = env.PayloadCanonical + " "
	if err := Verify(ctx, &tampered, baseOpts); err == nil {
		t.Fatalf("expected tampered canonical payload to fail signature verification")
	}

	// 5. Untrusted signer must fail.
	otherKey := filepath.Join(dir, "other_key")
	if _, _, err := Keygen(ctx, otherKey, "rogue"); err != nil {
		t.Fatal(err)
	}
	untrustedEnv, err := Sign(ctx, payload, otherKey, "rogue")
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(ctx, untrustedEnv, baseOpts); err == nil {
		t.Fatalf("expected untrusted signer to fail verification")
	}
}
