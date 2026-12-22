package runtime

import "testing"

const digestA = "sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const digestB = "sha256:" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func TestParseContainerInspectUsesIndexDescriptorDigest(t *testing.T) {
	// A variant digest appears after the index digest in the output; the old
	// LastIndex scan picked the variant. The index descriptor is the image's identity.
	raw := `[{"id":"aaaa","configuration":{"name":"x:1","descriptor":{"digest":"` + digestA + `","size":1}},
	"variants":[{"digest":"` + digestB + `","size":2}]}]`

	got, err := parseContainerInspect([]byte(raw))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != digestA {
		t.Fatalf("got %q, want %q", got, digestA)
	}
}

func TestParseContainerInspectFallsBackToID(t *testing.T) {
	raw := `[{"id":"` + digestA[len("sha256:"):] + `","configuration":{"name":"x:1"}}]`

	got, err := parseContainerInspect([]byte(raw))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != digestA {
		t.Fatalf("got %q, want %q", got, digestA)
	}
}

func TestParseContainerInspectRejectsBadInput(t *testing.T) {
	cases := map[string]string{
		"not json":       `image not found`,
		"empty array":    `[]`,
		"no digest":      `[{"configuration":{"name":"x:1"}}]`,
		"short digest":   `[{"configuration":{"descriptor":{"digest":"sha256:abc"}}}]`,
		"non-hex digest": `[{"configuration":{"descriptor":{"digest":"sha256:` + "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz" + `"}}}]`,
		"two images":     `[{"id":"a"},{"id":"b"}]`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := parseContainerInspect([]byte(raw)); err == nil {
				t.Fatalf("expected error, got %q", got)
			}
		})
	}
}
