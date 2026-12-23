package executor

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// runGoTest must not write into the work dir: the signer and `oui-check run`
// mount it read-only, and `go build ./...` on a lone main package would
// otherwise write the binary next to the sources.
func TestRunGoTestReadOnlyMainPackage(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/ro\n\ngo 1.24\n")
	write("main.go", "package main\n\nfunc main() {}\n")

	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil {
		_ = f.Close()
		t.Skip("cannot make a read-only dir here (running as root?)")
	}

	var out bytes.Buffer
	err := runGoTest(context.Background(), Options{
		WorkDir:     dir,
		GoTestFlags: "-count=1",
		Stdout:      &out,
		Stderr:      &out,
	})
	if err != nil {
		t.Fatalf("runGoTest on read-only dir: %v\n%s", err, out.String())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("work dir changed, now has %d entries", len(entries))
	}
}
