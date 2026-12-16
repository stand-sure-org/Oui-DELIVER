package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stand-sure-org/Oui-DELIVER/checks/internal/attest"
)

func TestTagForKeyConstraints(t *testing.T) {
	k := Key{
		Repo:      "stand-sure-org/Some_Very_Long_Repository_Name_With_Mixed_Case_And_Extra_Segments_1234567890_1234567890",
		Check:     "vulnerabilities",
		InputHash: "ABCDEF0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
	}
	tag := TagForKey(k)
	if len(tag) > 128 {
		t.Fatalf("tag exceeds OCI 128-char limit (%d): %s", len(tag), tag)
	}
	if strings.ToLower(tag) != tag {
		t.Fatalf("expected lowercase tag, got %s", tag)
	}
	if !strings.HasSuffix(tag, "-vulnerabilities-abcdef0123456789abcdef0123456789") {
		t.Fatalf("unexpected tag suffix: %s", tag)
	}
}

func TestFileStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := Open("file://" + t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	k := Key{Repo: "stand-sure-org/Oui-DELIVER", Check: "shellcheck", InputHash: "0123456789abcdef0123456789abcdef"}
	if _, err := st.Get(ctx, k); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	want := &attest.Envelope{
		Payload: attest.Payload{
			Schema:    attest.SchemaVersion,
			Repo:      k.Repo,
			Check:     k.Check,
			InputHash: k.InputHash,
			Status:    "pass",
		},
		PayloadCanonical: `{"status":"pass"}`,
		SignerPrincipal:  "standsure",
		Signature:        "-----BEGIN SSH SIGNATURE-----\nfake\n-----END SSH SIGNATURE-----",
	}
	if err := st.Put(ctx, k, want); err != nil {
		t.Fatalf("Put: %v", err)
	}

	got, err := st.Get(ctx, k)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.SignerPrincipal != want.SignerPrincipal || got.Payload.InputHash != want.Payload.InputHash {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got, want)
	}
}
