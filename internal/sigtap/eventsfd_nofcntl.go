//go:build openbsd || aix

package sigtap

// This file is the --events-fd support for Unix systems where Go's syscall
// package cannot make a raw fcntl(2) call: on OpenBSD it returns ENOSYS
// (OpenBSD 7.5 removed indirect system calls), and on AIX syscall.Syscall
// always fails with EINVAL. --events-fd is rejected during validation there,
// so the package only needs getFlags to build (docs/SPEC.md §2).

import "syscall"

// eventsFDSupported says whether --events-fd works on this platform.
const eventsFDSupported = false

// getFlags is never reached because run rejects --events-fd first.
func getFlags(int) (int, error) { return 0, syscall.ENOSYS }
