package hasher

import (
	"context"
	"testing"
	"time"
)

// go test reads more than .go files: testdata fixtures and //go:embed files
// live in or below a package directory. Those must change go-test's hash,
// while files outside every package directory must not.
func TestGoTestHashCoversPackageDirFiles(t *testing.T) {
	repo := initTestRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	writeAndCommit(t, repo, map[string]string{
		"go.mod":                     "module example.com/x\n\ngo 1.24\n",
		"cmd/app/main.go":            "package main\n\nfunc main() {}\n",
		"cmd/app/testdata/case.json": `{"want": 1}` + "\n",
		"cmd/app/assets/page.html":   "<p>v1</p>\n",
		".pilot/noop":                "a\n",
	}, "initial")

	hash := func(check string) string {
		t.Helper()
		res, err := ComputeInputHash(ctx, InputHashOptions{
			RepoDir: repo, Ref: "HEAD", Check: check, ImageDigest: "sha256:aaa", Now: now,
		})
		if err != nil {
			t.Fatalf("hash %s: %v", check, err)
		}
		return res.InputHash
	}

	test0, lint0 := hash(CheckGoTest), hash(CheckGoLint)

	writeAndCommit(t, repo, map[string]string{".pilot/noop": "b\n"}, "outside any package")
	if hash(CheckGoTest) != test0 {
		t.Fatal("a file outside every package directory changed go-test's hash")
	}

	writeAndCommit(t, repo, map[string]string{"cmd/app/testdata/case.json": `{"want": 2}` + "\n"}, "testdata")
	test1 := hash(CheckGoTest)
	if test1 == test0 {
		t.Fatal("a testdata edit did not change go-test's hash")
	}
	if hash(CheckGoLint) != lint0 {
		t.Fatal("a testdata edit changed go-lint's hash")
	}

	writeAndCommit(t, repo, map[string]string{"cmd/app/assets/page.html": "<p>v2</p>\n"}, "embedded asset")
	if hash(CheckGoTest) == test1 {
		t.Fatal("an edit below a package directory (embed) did not change go-test's hash")
	}
}
