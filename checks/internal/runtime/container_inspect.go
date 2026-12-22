package runtime

import (
	"encoding/json"
	"fmt"
	"strings"
)

// containerImage is the part of Apple `container image inspect` output that
// identifies an image: a JSON array of ImageResource, whose index descriptor
// digest is the image's identity. Each variant also carries a digest, which
// is why scanning the raw text for "sha256:" could pick the wrong one.
type containerImage struct {
	ID            string `json:"id"`
	Configuration struct {
		Descriptor struct {
			Digest string `json:"digest"`
		} `json:"descriptor"`
	} `json:"configuration"`
}

// parseContainerInspect returns the "sha256:<64 hex>" digest of the single
// image in raw. It prefers configuration.descriptor.digest and falls back to
// id, which holds the same hex without the algorithm prefix.
func parseContainerInspect(raw []byte) (string, error) {
	var images []containerImage
	if err := json.Unmarshal(raw, &images); err != nil {
		return "", fmt.Errorf("parse container inspect output: %w", err)
	}
	if len(images) != 1 {
		return "", fmt.Errorf("container inspect returned %d images, want 1", len(images))
	}

	img := images[0]
	digest := img.Configuration.Descriptor.Digest
	if digest == "" && img.ID != "" {
		digest = "sha256:" + img.ID
	}
	if !validSHA256Digest(digest) {
		return "", fmt.Errorf("container inspect output has no valid sha256 digest (got %q)", digest)
	}
	return digest, nil
}

func validSHA256Digest(d string) bool {
	hex, ok := strings.CutPrefix(d, "sha256:")
	if !ok || len(hex) != 64 {
		return false
	}
	for _, c := range hex {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}
