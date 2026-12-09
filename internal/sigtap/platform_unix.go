//go:build unix

package sigtap

// This file marks the platform as supported; the behavior is in run_unix.go.

import (
	"os"
	"os/signal"
	"syscall"
)

const platformSupported = true

// subscribeSIGPIPE subscribes SIGPIPE, never ignores it, so a write to a
// closed stdout or stderr returns EPIPE instead of killing the process (C5,
// G3) and no SIG_IGN would be inherited by children. The signals are drained
// and dropped for the life of the process.
func subscribeSIGPIPE() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGPIPE)
	go func() {
		for range ch {
		}
	}()
}
