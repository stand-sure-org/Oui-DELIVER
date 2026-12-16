package attest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	// SchemaVersion identifies the attestation payload schema.
	SchemaVersion = "oui-check.attestation/v1"
	// SSHNamespace scopes OpenSSH sshsig signatures to oui-check attestations.
	SSHNamespace = "oui-check.v1"
	// MediaType is the OCI artifact media type used in GHCR via ORAS.
	MediaType = "application/vnd.standsure.oui-check.attestation.v1+json"
)

var (
	// ErrSLSATagDisallowed is returned when verification is attempted in a tagged
	// or SLSA-enforced release context where local short-circuiting is forbidden.
	ErrSLSATagDisallowed = errors.New("short-circuiting from cached attestations is disallowed for tagged/SLSA releases")
)

// Payload is the signed attestation statement.
type Payload struct {
	Schema      string `json:"schema"`
	Repo        string `json:"repo"`
	Check       string `json:"check"`
	CommitSHA   string `json:"commit_sha"`
	TreeSHA     string `json:"tree_sha"`
	InputHash   string `json:"input_hash"`
	ImageDigest string `json:"image_digest"`
	Status      string `json:"status"`
	DurationMS  int64  `json:"duration_ms"`
	Runner      string `json:"runner"`
	TimeBucket  string `json:"time_bucket,omitempty"`
	CreatedAt   string `json:"created_at"`
}

// Envelope wraps the canonical payload bytes and its OpenSSH signature.
type Envelope struct {
	Payload          Payload `json:"payload"`
	PayloadCanonical string  `json:"payload_canonical"`
	SignerPrincipal  string  `json:"signer_principal"`
	Signature        string  `json:"signature"`
}

// VerifyOptions specifies trust and freshness constraints for attestation verification.
type VerifyOptions struct {
	AllowedSignersPath  string
	Repo                string
	Check               string
	InputHash           string
	ExpectedImageDigest string
	MaxAge              time.Duration
	Now                 time.Time
	RefType             string // e.g. GITHUB_REF_TYPE ("branch" or "tag")
	RequireSLSA         bool
}

// Sign serializes payload canonically and signs it using `ssh-keygen -Y sign`.
func Sign(ctx context.Context, payload Payload, privateKeyPath, principal string) (*Envelope, error) {
	if payload.Schema == "" {
		payload.Schema = SchemaVersion
	}
	if payload.CreatedAt == "" {
		payload.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if privateKeyPath == "" {
		return nil, fmt.Errorf("signing key path is required")
	}
	if principal == "" {
		return nil, fmt.Errorf("signer principal is required")
	}

	canonical, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "oui-check-sign-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	payloadFile := filepath.Join(tmpDir, "payload.json")
	if err := os.WriteFile(payloadFile, canonical, 0o600); err != nil {
		return nil, fmt.Errorf("write payload: %w", err)
	}

	cmd := exec.CommandContext(ctx, "ssh-keygen", "-Y", "sign", "-f", privateKeyPath, "-n", SSHNamespace, payloadFile)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ssh-keygen sign: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	sigBytes, err := os.ReadFile(payloadFile + ".sig")
	if err != nil {
		return nil, fmt.Errorf("read generated signature: %w", err)
	}

	return &Envelope{
		Payload:          payload,
		PayloadCanonical: string(canonical),
		SignerPrincipal:  principal,
		Signature:        string(sigBytes),
	}, nil
}

// Verify enforces SLSA tag policy, payload integrity, digest/TTL constraints,
// and cryptographic verification via `ssh-keygen -Y verify`.
func Verify(ctx context.Context, env *Envelope, opts VerifyOptions) error {
	if opts.RequireSLSA || strings.EqualFold(opts.RefType, "tag") {
		return ErrSLSATagDisallowed
	}
	if env == nil {
		return fmt.Errorf("attestation envelope is nil")
	}
	if opts.AllowedSignersPath == "" {
		return fmt.Errorf("allowed_signers path is required")
	}
	if env.PayloadCanonical == "" || env.Signature == "" || env.SignerPrincipal == "" {
		return fmt.Errorf("attestation envelope missing canonical payload, principal, or signature")
	}

	// Verify cryptographic signature over PayloadCanonical FIRST before trusting fields.
	if err := verifySSHSignature(ctx, opts.AllowedSignersPath, env.SignerPrincipal, env.PayloadCanonical, env.Signature); err != nil {
		return fmt.Errorf("signature verification failed: %w", err)
	}

	// Parse signed canonical bytes rather than trusting unverified outer Payload struct.
	var signed Payload
	if err := json.Unmarshal([]byte(env.PayloadCanonical), &signed); err != nil {
		return fmt.Errorf("unmarshal signed payload: %w", err)
	}
	if signed != env.Payload {
		return fmt.Errorf("envelope payload does not match signed canonical payload")
	}

	if signed.Schema != SchemaVersion {
		return fmt.Errorf("unsupported schema %q (want %q)", signed.Schema, SchemaVersion)
	}
	if signed.Status != "pass" {
		return fmt.Errorf("attestation status is %q (want pass)", signed.Status)
	}
	if opts.Repo != "" && signed.Repo != opts.Repo {
		return fmt.Errorf("repo mismatch: attestation=%q want=%q", signed.Repo, opts.Repo)
	}
	if opts.Check != "" && signed.Check != opts.Check {
		return fmt.Errorf("check mismatch: attestation=%q want=%q", signed.Check, opts.Check)
	}
	if opts.InputHash != "" && signed.InputHash != opts.InputHash {
		return fmt.Errorf("input_hash mismatch: attestation=%q want=%q", signed.InputHash, opts.InputHash)
	}
	if opts.ExpectedImageDigest != "" && signed.ImageDigest != opts.ExpectedImageDigest {
		return fmt.Errorf("image_digest mismatch: attestation=%q want=%q", signed.ImageDigest, opts.ExpectedImageDigest)
	}

	createdAt, err := time.Parse(time.RFC3339, signed.CreatedAt)
	if err != nil {
		return fmt.Errorf("invalid created_at %q: %w", signed.CreatedAt, err)
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if createdAt.After(now.Add(5 * time.Minute)) {
		return fmt.Errorf("attestation timestamp %s is in the future", signed.CreatedAt)
	}
	if opts.MaxAge > 0 && now.Sub(createdAt) > opts.MaxAge {
		return fmt.Errorf("attestation expired (age %s > max %s)", now.Sub(createdAt).Round(time.Second), opts.MaxAge)
	}

	return nil
}

func verifySSHSignature(ctx context.Context, allowedSignersPath, principal, payloadCanonical, sig string) error {
	tmpDir, err := os.MkdirTemp("", "oui-check-verify-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	sigFile := filepath.Join(tmpDir, "payload.sig")
	if err := os.WriteFile(sigFile, []byte(sig), 0o600); err != nil {
		return fmt.Errorf("write sig file: %w", err)
	}

	cmd := exec.CommandContext(ctx, "ssh-keygen", "-Y", "verify",
		"-f", allowedSignersPath,
		"-I", principal,
		"-n", SSHNamespace,
		"-s", sigFile,
	)
	cmd.Stdin = strings.NewReader(payloadCanonical)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		return fmt.Errorf("%w (%s)", err, detail)
	}
	return nil
}

// Keygen generates a new Ed25519 signing keypair and returns the public key and
// a ready-to-paste allowed_signers entry scoped to SSHNamespace.
func Keygen(ctx context.Context, privateKeyPath, principal string) (pubKey, allowedSignerLine string, err error) {
	if privateKeyPath == "" || principal == "" {
		return "", "", fmt.Errorf("key path and principal are required")
	}
	if err := os.MkdirAll(filepath.Dir(privateKeyPath), 0o700); err != nil {
		return "", "", fmt.Errorf("mkdir key dir: %w", err)
	}
	cmd := exec.CommandContext(ctx, "ssh-keygen", "-t", "ed25519", "-N", "", "-C", principal, "-f", privateKeyPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("ssh-keygen: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	if err := os.Chmod(privateKeyPath, 0o600); err != nil {
		return "", "", fmt.Errorf("chmod key: %w", err)
	}
	rawPub, err := os.ReadFile(privateKeyPath + ".pub")
	if err != nil {
		return "", "", fmt.Errorf("read public key: %w", err)
	}
	fields := strings.Fields(string(rawPub))
	if len(fields) < 2 {
		return "", "", fmt.Errorf("unexpected public key format")
	}
	pub := fields[0] + " " + fields[1]
	line := fmt.Sprintf(`%s namespaces="%s" %s`, principal, SSHNamespace, pub)
	return strings.TrimSpace(string(rawPub)), line, nil
}
