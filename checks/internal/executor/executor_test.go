package executor

import (
	"strings"
	"testing"
)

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

func TestNodeOutdatedArgs(t *testing.T) {
	cases := []struct {
		name string
		opts Options
		want []string
	}{
		{"defaults fail on any upgrade", Options{}, []string{"--errorLevel", "2"}},
		{"cooldown zero is off", Options{OutdatedCooldownDays: 0}, []string{"--errorLevel", "2"}},
		{"all options", Options{OutdatedTarget: "minor", IgnoredOutdated: "vite,react", OutdatedCooldownDays: 7},
			[]string{"--errorLevel", "2", "--target", "minor", "--reject", "vite,react", "--cooldown", "7"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nodeOutdatedArgs(tc.opts)
			if strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
