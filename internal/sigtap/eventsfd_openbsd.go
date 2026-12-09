//go:build openbsd

package sigtap

// This file is the OpenBSD build of the --events-fd support: Go's syscall
// package on OpenBSD returns ENOSYS for raw fcntl(2) calls (OpenBSD 7.5
// removed indirect system calls), so --events-fd is rejected during
// validation and the package only needs getFlags to build.

import "syscall"

// eventsFDSupported says whether --events-fd works on this platform.
const eventsFDSupported = false

// getFlags is never reached because run rejects --events-fd first.
func getFlags(int) (int, error) { return 0, syscall.ENOSYS }
