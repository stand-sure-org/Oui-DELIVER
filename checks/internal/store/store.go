package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/attest"
)

// ErrNotFound indicates no attestation exists for the requested key.
var ErrNotFound = errors.New("attestation not found")

// Key uniquely identifies an attestation in a store.
type Key struct {
	Repo      string
	Check     string
	InputHash string
}

// Store persists and retrieves signed check attestations.
type Store interface {
	Put(ctx context.Context, key Key, env *attest.Envelope) error
	Get(ctx context.Context, key Key) (*attest.Envelope, error)
	Describe() string
}

var nonTagChars = regexp.MustCompile(`[^a-z0-9._-]+`)

// TagForKey returns an OCI-compliant deterministic tag (<= 128 chars).
func TagForKey(key Key) string {
	repo := sanitizeSegment(strings.ReplaceAll(key.Repo, "/", "-"))
	check := sanitizeSegment(key.Check)
	hash := strings.ToLower(strings.TrimSpace(key.InputHash))
	if len(hash) > 32 {
		hash = hash[:32]
	}
	if repo == "" {
		repo = "repo"
	}
	// Reserve room for "-" + check + "-" + 32-char hash within 128-char OCI limit.
	maxRepoLen := 128 - len(check) - len(hash) - 2
	if maxRepoLen < 8 {
		maxRepoLen = 8
	}
	if len(repo) > maxRepoLen {
		repo = strings.TrimRight(repo[:maxRepoLen], ".-_")
	}
	return fmt.Sprintf("%s-%s-%s", repo, check, hash)
}

func sanitizeSegment(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonTagChars.ReplaceAllString(s, "-")
	return strings.Trim(s, ".-_")
}

// Open constructs a Store from a URI:
//   - "oci://ghcr.io/stand-sure-org/oui-check-attestations"
//   - "file:///path/to/cache" or a plain filesystem directory path
func Open(uri string) (Store, error) {
	if uri == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home dir: %w", err)
		}
		return &FileStore{Dir: filepath.Join(home, ".cache", "oui-check", "attestations")}, nil
	}
	if strings.HasPrefix(uri, "oci://") {
		repo := strings.TrimPrefix(uri, "oci://")
		if repo == "" {
			return nil, fmt.Errorf("empty OCI repository in %q", uri)
		}
		return &OCIStore{Repository: strings.TrimSuffix(repo, "/")}, nil
	}
	dir := strings.TrimPrefix(uri, "file://")
	return &FileStore{Dir: dir}, nil
}

// FileStore stores attestations as JSON files on disk.
type FileStore struct {
	Dir string
}

func (f *FileStore) Describe() string {
	return "file://" + f.Dir
}

func (f *FileStore) pathFor(key Key) string {
	return filepath.Join(f.Dir, TagForKey(key)+".json")
}

func (f *FileStore) Put(_ context.Context, key Key, env *attest.Envelope) error {
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return fmt.Errorf("mkdir store dir: %w", err)
	}
	data, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal envelope: %w", err)
	}
	dest := f.pathFor(key)
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write temp attestation: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename attestation: %w", err)
	}
	return nil
}

func (f *FileStore) Get(_ context.Context, key Key) (*attest.Envelope, error) {
	data, err := os.ReadFile(f.pathFor(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("read attestation: %w", err)
	}
	var env attest.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("unmarshal attestation: %w", err)
	}
	return &env, nil
}

// OCIStore stores attestations as OCI 1.1 artifacts in GHCR (or any OCI registry)
// via the `oras` CLI.
type OCIStore struct {
	Repository string
}

func (o *OCIStore) Describe() string {
	return "oci://" + o.Repository
}

func (o *OCIStore) ref(key Key) string {
	return o.Repository + ":" + TagForKey(key)
}

func (o *OCIStore) Put(ctx context.Context, key Key, env *attest.Envelope) error {
	if _, err := exec.LookPath("oras"); err != nil {
		return fmt.Errorf("oras CLI not found on PATH (required for %s)", o.Describe())
	}
	data, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal envelope: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "oui-check-oci-push-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := os.WriteFile(filepath.Join(tmpDir, "attestation.json"), data, 0o600); err != nil {
		return fmt.Errorf("write attestation file: %w", err)
	}

	ref := o.ref(key)
	cmd := exec.CommandContext(ctx, "oras", "push",
		"--artifact-type", attest.MediaType,
		"--annotation", "org.opencontainers.image.title=oui-check-attestation",
		"--annotation", "io.standsure.oui-check.repo="+key.Repo,
		"--annotation", "io.standsure.oui-check.check="+key.Check,
		ref,
		"attestation.json:"+attest.MediaType,
	)
	cmd.Dir = tmpDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("oras push %s: %w (%s)", ref, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (o *OCIStore) Get(ctx context.Context, key Key) (*attest.Envelope, error) {
	if _, err := exec.LookPath("oras"); err != nil {
		return nil, fmt.Errorf("oras CLI not found on PATH (required for %s)", o.Describe())
	}

	tmpDir, err := os.MkdirTemp("", "oui-check-oci-pull-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	ref := o.ref(key)
	cmd := exec.CommandContext(ctx, "oras", "pull", "-o", tmpDir, ref)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.ToLower(stderr.String())
		if strings.Contains(msg, "not found") || strings.Contains(msg, "manifest unknown") || strings.Contains(msg, "404") {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("oras pull %s: %w (%s)", ref, err, strings.TrimSpace(stderr.String()))
	}

	data, err := os.ReadFile(filepath.Join(tmpDir, "attestation.json"))
	if err != nil {
		return nil, fmt.Errorf("read pulled attestation: %w", err)
	}
	var env attest.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("unmarshal pulled attestation: %w", err)
	}
	return &env, nil
}
