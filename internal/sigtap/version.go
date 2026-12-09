package sigtap

// This file resolves the version that --version and --describe report.

import (
	"regexp"
	"runtime/debug"
)

// version is set for release builds with
// -ldflags "-X github.com/zaubermaerchen/sigtap/internal/sigtap.version=...".
var version string

// pseudoVersionPattern matches the pseudo-versions the go command makes for
// untagged commits, so they are not reported as releases.
var pseudoVersionPattern = regexp.MustCompile(`^v[0-9]+\.(0\.0-|\d+\.\d+-([^+]*\.)?0\.)\d{14}-[A-Za-z0-9]+(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

// resolveVersion prefers the linker value, then a tagged module version from
// the build information, and otherwise reports "dev".
func resolveVersion(linkerVersion string, info *debug.BuildInfo, ok bool) string {
	if linkerVersion != "" {
		return linkerVersion
	}
	if !ok || info == nil {
		return "dev"
	}
	v := info.Main.Version
	if v == "" || v == "(devel)" || pseudoVersionPattern.MatchString(v) || vcsModified(info) {
		return "dev"
	}
	return v
}

func vcsModified(info *debug.BuildInfo) bool {
	for _, s := range info.Settings {
		if s.Key == "vcs.modified" && s.Value == "true" {
			return true
		}
	}
	return false
}

func currentVersion() string {
	info, ok := debug.ReadBuildInfo()
	return resolveVersion(version, info, ok)
}
