//go:build unix && !openbsd && !aix

package sigtap

// This file tests openEventsFD in-process where fcntl(2) is available: the
// close-on-exec guard on the caller's descriptor (interface spec G5) and that
// the status flags of the shared open file description stay untouched.

import (
	"syscall"
	"testing"
)

func fcntlGet(t *testing.T, fd int, cmd uintptr) int {
	t.Helper()
	v, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), cmd, 0)
	if errno != 0 {
		t.Fatal(errno)
	}
	return int(v)
}

func TestOpenEventsFDSetsCloexecOnCallersDescriptor(t *testing.T) {
	r, w := newPipe(t)
	defer syscall.Close(r)
	defer syscall.Close(w)
	if err := syscall.SetNonblock(w, true); err != nil {
		t.Fatal(err)
	}
	// newPipe may already set close-on-exec; start from a known state.
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(w), syscall.F_SETFD, 0); errno != 0 {
		t.Fatal(errno)
	}
	before := fcntlGet(t, w, syscall.F_GETFL)

	sink, err := openEventsFD(w, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer sink.close()

	if fcntlGet(t, w, syscall.F_GETFD)&syscall.FD_CLOEXEC == 0 {
		t.Error("FD_CLOEXEC is not set on the caller's descriptor")
	}
	if fcntlGet(t, sink.fd, syscall.F_GETFD)&syscall.FD_CLOEXEC == 0 {
		t.Error("FD_CLOEXEC is not set on the duplicate")
	}
	if after := fcntlGet(t, w, syscall.F_GETFL); after != before || after&syscall.O_NONBLOCK == 0 {
		t.Errorf("status flags changed: before %#x, after %#x", before, after)
	}
}
