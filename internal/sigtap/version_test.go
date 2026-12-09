package sigtap

// This file tests how the reported version is chosen.

import (
	"runtime/debug"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	info := func(version string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}, Settings: settings}
	}
	modified := debug.BuildSetting{Key: "vcs.modified", Value: "true"}
	clean := debug.BuildSetting{Key: "vcs.modified", Value: "false"}

	tests := []struct {
		name   string
		linker string
		info   *debug.BuildInfo
		ok     bool
		want   string
	}{
		{"linker value wins", "v1.0.0", info("v2.0.0"), true, "v1.0.0"},
		{"tagged build info", "", info("v0.1.0"), true, "v0.1.0"},
		{"tagged build info with clean tree", "", info("v0.1.0", clean), true, "v0.1.0"},
		{"no build info", "", nil, false, "dev"},
		{"build info not ok", "", info("v0.1.0"), false, "dev"},
		{"empty version", "", info(""), true, "dev"},
		{"devel", "", info("(devel)"), true, "dev"},
		{"pseudo version", "", info("v0.0.0-20261209010203-abcdef123456"), true, "dev"},
		{"post-release pseudo version", "", info("v0.1.1-0.20261209010203-abcdef123456"), true, "dev"},
		{"pseudo version with metadata", "", info("v0.1.1-0.20261209010203-abcdef123456+dirty"), true, "dev"},
		{"modified tree", "", info("v0.1.0", modified), true, "dev"},
		{"prerelease tag is a real version", "", info("v0.1.0-rc.1"), true, "v0.1.0-rc.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveVersion(tt.linker, tt.info, tt.ok); got != tt.want {
				t.Fatalf("resolveVersion = %q, want %q", got, tt.want)
			}
		})
	}
}
