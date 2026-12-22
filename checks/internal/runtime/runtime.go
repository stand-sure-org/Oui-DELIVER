package runtime

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// Kind identifies a supported local container runtime.
type Kind string

const (
	Docker    Kind = "docker"
	Container Kind = "container" // Apple native container CLI
	Podman    Kind = "podman"
)

// CacheMount defines a persistent Linux-native named cache volume mount.
type CacheMount struct {
	VolumeName string
	TargetPath string
}

// RunSpec describes a single containerized check invocation.
type RunSpec struct {
	Image        string
	WorktreeDir  string
	GitCommonDir string
	ReadOnlyWork bool
	CacheVolumes []CacheMount
	Env          []string
	Command      []string
	Stdout       io.Writer
	Stderr       io.Writer
}

// Detect chooses a container runtime. When preferred is empty or "auto", it
// probes docker (OrbStack/Docker), Apple container, then podman.
func Detect(preferred string) (Kind, error) {
	p := strings.ToLower(strings.TrimSpace(preferred))
	if p != "" && p != "auto" {
		k := Kind(p)
		switch k {
		case Docker, Container, Podman:
			if _, err := exec.LookPath(string(k)); err != nil {
				return "", fmt.Errorf("requested runtime %q not found on PATH", k)
			}
			return k, nil
		default:
			return "", fmt.Errorf("unsupported runtime %q (supported: docker, container, podman)", preferred)
		}
	}

	for _, candidate := range []Kind{Docker, Container, Podman} {
		if _, err := exec.LookPath(string(candidate)); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no supported container runtime found on PATH (tried: docker, container, podman)")
}

// BuildRunArgs constructs runtime-specific CLI arguments for executing a check
// against a detached git worktree. Mounting both the worktree and .git common
// dir at identical host paths lets git and gitleaks resolve the worktree .git
// pointer seamlessly inside the container.
func BuildRunArgs(kind Kind, spec RunSpec) []string {
	args := []string{"run", "--rm"}

	wtMount := spec.WorktreeDir + ":" + spec.WorktreeDir
	if spec.ReadOnlyWork {
		wtMount += ":ro"
	}
	args = append(args, "-v", wtMount)

	if spec.GitCommonDir != "" && spec.GitCommonDir != spec.WorktreeDir {
		// Always mount .git common dir read-only so container checks cannot mutate repo history.
		args = append(args, "-v", spec.GitCommonDir+":"+spec.GitCommonDir+":ro")
	}

	// Named volumes are supported directly by docker and podman; Apple container
	// uses --volume <name>:<target> as well (1.x+).
	for _, cm := range spec.CacheVolumes {
		if cm.VolumeName == "" || cm.TargetPath == "" {
			continue
		}
		args = append(args, "-v", cm.VolumeName+":"+cm.TargetPath)
	}

	args = append(args, "-w", spec.WorktreeDir)
	for _, e := range spec.Env {
		args = append(args, "-e", e)
	}

	args = append(args, spec.Image)
	args = append(args, spec.Command...)
	return args
}

// Run executes the containerized check and streams stdout/stderr.
func Run(ctx context.Context, kind Kind, spec RunSpec) error {
	args := BuildRunArgs(kind, spec)
	cmd := exec.CommandContext(ctx, string(kind), args...)
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	return cmd.Run()
}

// ResolveImageDigest resolves an immutable sha256 digest for image.
// If image already ends with @sha256:..., that digest is returned directly.
// Otherwise the local runtime is inspected for RepoDigests or Image ID.
func ResolveImageDigest(ctx context.Context, kind Kind, image string) (string, error) {
	if idx := strings.LastIndex(image, "@sha256:"); idx != -1 {
		return image[idx+1:], nil
	}

	var args []string
	switch kind {
	case Docker, Podman:
		args = []string{"image", "inspect", "--format", "{{if .RepoDigests}}{{index .RepoDigests 0}}{{else}}{{.Id}}{{end}}", image}
	case Container:
		args = []string{"image", "inspect", image}
	default:
		return "", fmt.Errorf("unsupported runtime %q", kind)
	}

	cmd := exec.CommandContext(ctx, string(kind), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("inspect image %q via %s: %w (%s)", image, kind, err, strings.TrimSpace(stderr.String()))
	}

	if kind == Container {
		return parseContainerInspect(stdout.Bytes())
	}

	raw := strings.TrimSpace(stdout.String())
	if idx := strings.LastIndex(raw, "sha256:"); idx != -1 {
		// Extract "sha256:" + 64 hex chars if present.
		rest := raw[idx:]
		if len(rest) >= 71 {
			return rest[:71], nil
		}
		return strings.Fields(rest)[0], nil
	}
	return "", fmt.Errorf("could not extract sha256 digest from %s inspect output: %q", kind, raw)
}
