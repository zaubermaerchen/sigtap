//go:build !unix

package sigtap

// This file is the non-Unix build: only the metadata options work. Any other
// invocation is a startup failure (docs/SPEC.md §2), reported after argument
// validation so usage mistakes are still reported as such.

import "io"

const (
	platformSupported = false
	eventsFDSupported = false
)

// subscribeSIGPIPE does nothing: there is no SIGPIPE to subscribe.
func subscribeSIGPIPE() {}

func run(_ options, _, stderr io.Writer) int {
	writeDiagnostic(stderr, "sigtap: this platform is not supported; only --help, --version and --describe work (Unix-like systems only)\n")
	return exitUsage
}
