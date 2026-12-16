package executor

import "testing"

func TestBuildAuditCIConfig(t *testing.T) {
	cases := []struct {
		level string
		want  string
	}{
		{"", `{"moderate":true}`},
		{"low", `{"low":true}`},
		{"moderate", `{"moderate":true}`},
		{"high", `{"high":true}`},
		{"critical", `{"critical":true}`},
	}
	for _, tc := range cases {
		got, err := buildAuditCIConfig(tc.level)
		if err != nil {
			t.Fatalf("buildAuditCIConfig(%q) unexpected error: %v", tc.level, err)
		}
		if string(got) != tc.want {
			t.Fatalf("buildAuditCIConfig(%q) = %s, want %s", tc.level, string(got), tc.want)
		}
	}

	if _, err := buildAuditCIConfig("invalid"); err == nil {
		t.Fatalf("expected error for invalid audit level")
	}
}
