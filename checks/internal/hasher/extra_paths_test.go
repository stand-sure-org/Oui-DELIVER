package hasher

import (
	"context"
	"testing"
	"time"
)

// A check can read a file the per-check filter would not pick up, such as an
// audit config with a custom name. ExtraPaths binds that file's content to
// the hash, so editing it cannot reuse an attestation made before the edit.
func TestComputeInputHashExtraPaths(t *testing.T) {
	repo := initTestRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	writeAndCommit(t, repo, map[string]string{
		"package.json":          "{}\n",
		".github/my-audit.json": `{"moderate": true}` + "\n",
	}, "initial")

	hash := func(extra ...string) string {
		t.Helper()
		res, err := ComputeInputHash(ctx, InputHashOptions{
			RepoDir: repo, Ref: "HEAD", Check: CheckNodeAudit, ImageDigest: "sha256:aaa", Now: now,
			ExtraPaths: extra,
		})
		if err != nil {
			t.Fatalf("hash: %v", err)
		}
		return res.InputHash
	}

	plain1 := hash()
	extra1 := hash(".github/my-audit.json")
	if extra1 == plain1 {
		t.Fatal("ExtraPaths did not change the hash")
	}
	if got := hash("./.github/my-audit.json"); got != extra1 {
		t.Fatalf("./-prefixed spelling hashed differently: %s vs %s", got, extra1)
	}
	if got := hash(".github/missing.json"); got == plain1 {
		t.Fatal("a missing extra path must still be recorded in the hash")
	}

	writeAndCommit(t, repo, map[string]string{
		".github/my-audit.json": `{"critical": true}` + "\n",
	}, "loosen audit")

	if got := hash(); got != plain1 {
		t.Fatal("without ExtraPaths a custom-named config is not hashed; test premise broken")
	}
	if got := hash(".github/my-audit.json"); got == extra1 {
		t.Fatal("editing the extra file did not change the hash")
	}
}
