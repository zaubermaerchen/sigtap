//go:build !unix

package sigtap

// This file is the non-Unix build: only the metadata options work. Any other
// invocation is a startup failure (docs/SPEC.md §2), reported after argument
// validation so usage mistakes are still reported as such.

import (
	"fmt"
	"io"
)

const (
	platformSupported = false
	eventsFDSupported = false
)

func run(_ options, _, stderr io.Writer) int {
	_, _ = fmt.Fprintln(stderr, "sigtap: this platform is not supported; only --help, --version and --describe work (Unix-like systems only)")
	return exitUsage
}
