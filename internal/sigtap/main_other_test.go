//go:build !unix

package sigtap

// This file tests the non-Unix build (docs/SPEC.md §2, §9): everything but the
// metadata options fails with status 2 and has no side effects. It can only be
// compile-checked where the tests are cross-built from a Unix host.

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestUnsupportedPlatformStartupFails(t *testing.T) {
	dir := t.TempDir()
	pid := filepath.Join(dir, "p")
	for _, args := range [][]string{{"USR1"}, {"--pidfile", pid, "USR1"}} {
		var stdout, stderr bytes.Buffer
		if code := Main(args, &stdout, &stderr); code != 2 {
			t.Errorf("Main(%q) = %d, want 2", args, code)
		}
		if stdout.Len() != 0 {
			t.Errorf("Main(%q) wrote to stdout: %q", args, &stdout)
		}
		if stderr.Len() == 0 {
			t.Errorf("Main(%q) wrote no diagnostic", args)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("directory entries = %v, %v; want none", entries, err)
	}
}

func TestUnsupportedPlatformMetaOptionsStillWork(t *testing.T) {
	for _, args := range [][]string{{"--describe"}, {"--version"}, {"--help"}, {"-h"}} {
		var stdout, stderr bytes.Buffer
		if code := Main(args, &stdout, &stderr); code != 0 {
			t.Errorf("Main(%q) = %d, want 0; stderr %q", args, code, &stderr)
		}
		if stdout.Len() == 0 {
			t.Errorf("Main(%q) wrote nothing to stdout", args)
		}
	}
}
