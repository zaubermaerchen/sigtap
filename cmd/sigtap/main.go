// Command sigtap writes each Unix signal it receives to standard output as one
// JSONL record. See docs/SPEC.md for the specification.
package main

import (
	"os"

	"github.com/zaubermaerchen/sigtap/internal/sigtap"
)

func main() {
	os.Exit(sigtap.Main(os.Args[1:], os.Stdout, os.Stderr))
}
