//go:build unix

package sigtap

// This file implements the --events-fd output with the best-effort profile
// (docs/SPEC.md §6, interface spec O2.4, C7): the descriptor is validated up
// front, duplicated, and written without ever blocking.

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"syscall"
)

// eventSink writes event lines to a duplicate of the caller's descriptor.
// After the first failure it stops writing, because a best-effort stream may
// lose events but must never hold up the main work.
type eventSink struct {
	mu   sync.Mutex
	fd   int
	off  bool
	warn func(msg string) // must not block; called with mu held
}

// openEventsFD validates descriptor n and returns a sink writing to a
// duplicate of it. The caller's descriptor is neither modified nor closed:
// O_NONBLOCK belongs to the shared open file description, so only the caller
// may set it (C7). The duplicate is close-on-exec, and so is the caller's
// descriptor n, as a guard for interface spec G5 (FD_CLOEXEC is a per-descriptor
// flag, so this does not touch the status flags of the shared description).
// sigtap starts no children, so syscall.ForkLock is not needed.
func openEventsFD(n int, warn func(string)) (*eventSink, error) {
	bad := func(format string, a ...any) (*eventSink, error) {
		return nil, fmt.Errorf("--events-fd %d: %s", n, fmt.Sprintf(format, a...))
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(n, &st); err != nil {
		return bad("%v", err)
	}
	switch uint32(st.Mode) & syscall.S_IFMT {
	case syscall.S_IFIFO, syscall.S_IFSOCK:
	default:
		return bad("not a FIFO or socket")
	}
	flags, err := getFlags(n)
	if err != nil {
		return bad("%v", err)
	}
	if acc := flags & syscall.O_ACCMODE; acc != syscall.O_WRONLY && acc != syscall.O_RDWR {
		return bad("not writable")
	}
	if flags&syscall.O_NONBLOCK == 0 {
		return bad("O_NONBLOCK is not set; the caller must set it (best-effort profile)")
	}
	fd, err := syscall.Dup(n)
	if err != nil {
		return bad("%v", err)
	}
	syscall.CloseOnExec(fd)
	syscall.CloseOnExec(n)
	return &eventSink{fd: fd, warn: warn}, nil
}

// emit writes one event line. A failure disables the sink and warns once.
func (s *eventSink) emit(line []byte) { s.write(line, false) }

// emitLast writes a final event line and disables the sink.
func (s *eventSink) emitLast(line []byte) { s.write(line, true) }

func (s *eventSink) write(line []byte, last bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.off {
		return
	}
	if err := s.writeOnce(line); err != nil {
		s.warn(fmt.Sprintf("events-fd: %v; event output disabled", err))
	}
	if last {
		s.off = true
	}
}

// writeOnce makes a single non-blocking write. O_NONBLOCK is re-checked on
// every call, because the caller could have cleared it on the shared open file
// description (the check cannot close the window before the write itself).
func (s *eventSink) writeOnce(line []byte) error {
	flags, err := getFlags(s.fd)
	if err != nil {
		s.off = true
		return err
	}
	if flags&syscall.O_NONBLOCK == 0 {
		s.off = true
		return errors.New("O_NONBLOCK was cleared by the caller")
	}
	for {
		n, err := syscall.Write(s.fd, line)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			s.off = true
			return err
		}
		if n != len(line) {
			s.off = true
			return io.ErrShortWrite
		}
		return nil
	}
}

func (s *eventSink) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.off = true
	_ = syscall.Close(s.fd)
}
