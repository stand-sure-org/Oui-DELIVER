package runtime

import (
	"slices"
	"testing"
)

func TestBuildRunArgsDualGitMountsAndCaches(t *testing.T) {
	spec := RunSpec{
		Image:        "oui-check-generic:local",
		WorktreeDir:  "/tmp/oui-check-abc/src",
		GitCommonDir: "/Users/dev/repos/myrepo/.git",
		ReadOnlyWork: true,
		CacheVolumes: []CacheMount{
			{VolumeName: "oui-check-cache-go", TargetPath: "/go/pkg/mod"},
		},
		Command: []string{"oui-check", "exec", "gitleaks"},
	}

	for _, kind := range []Kind{Docker, Container, Podman} {
		args := BuildRunArgs(kind, spec)
		wantSubs := []string{
			"/tmp/oui-check-abc/src:/tmp/oui-check-abc/src:ro",
			"/Users/dev/repos/myrepo/.git:/Users/dev/repos/myrepo/.git:ro",
			"oui-check-cache-go:/go/pkg/mod",
			"/tmp/oui-check-abc/src",
			"oui-check-generic:local",
		}
		for _, w := range wantSubs {
			if !slices.Contains(args, w) {
				t.Fatalf("runtime %s args %v missing %q", kind, args, w)
			}
		}
	}
}
