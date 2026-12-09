//go:build unix && !openbsd && !aix

package sigtap

// This file provides the fcntl(2) access --events-fd needs on Unix systems
// where raw fcntl system calls work.

import "syscall"

// eventsFDSupported says whether --events-fd works on this platform.
const eventsFDSupported = true

func getFlags(fd int) (int, error) {
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFL, 0)
	if errno != 0 {
		return 0, errno
	}
	return int(flags), nil
}
