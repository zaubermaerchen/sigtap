//go:build openbsd

package sigtap

// This file tests that OpenBSD rejects --events-fd before any side effect,
// because raw fcntl(2) system calls return ENOSYS there. It can only be
// compile-checked from a non-OpenBSD host.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEventsFDIsRejectedOnOpenBSD(t *testing.T) {
	pid := filepath.Join(t.TempDir(), "sigtap.pid")
	var stdout, stderr bytes.Buffer
	code := Main([]string{"--pidfile", pid, "--events-fd", "3", "USR1"}, &stdout, &stderr)
	if code != exitUsage || stdout.Len() != 0 {
		t.Fatalf("code = %d, stdout = %q, want 2 and empty stdout", code, &stdout)
	}
	if got := stderr.String(); !strings.HasPrefix(got, "sigtap: ") || !strings.Contains(got, "--events-fd is not supported on this platform") {
		t.Fatalf("stderr = %q, want the unsupported diagnostic", got)
	}
	if _, err := os.Lstat(pid); !os.IsNotExist(err) {
		t.Fatalf("pidfile was created: %v", err)
	}
}
