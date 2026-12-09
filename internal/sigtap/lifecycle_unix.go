//go:build unix

package sigtap

// This file synchronizes PID file creation with termination (interface spec
// O1 "作成と終了の同期", G6), using lapid to create and remove the file.

import (
	"sync"

	"github.com/zaubermaerchen/lapid"
)

// pidLifecycle makes PID file creation and the removal on termination
// mutually exclusive. Only file operations run under the lock, never output
// I/O, so termination does not wait on a blocked write (C4.3).
type pidLifecycle struct {
	mu          sync.Mutex
	terminating bool

	// pf is kept until end so lapid keeps the file open: the descriptor is
	// what lets Remove tell our file from a replacement (lapid docs/SPEC.md §6).
	pf *lapid.File
}

// publish creates the PID file unless termination has already begun, in which
// case it creates nothing and returns false.
func (l *pidLifecycle) publish(path string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.terminating {
		return false, nil
	}
	pf, err := lapid.Create(path)
	if err != nil {
		return false, err
	}
	l.pf = pf
	return true, nil
}

// stop marks termination as begun and then runs mark, if any, while still
// holding the lock, so the caller's own record of "termination began" changes
// at the same point as the decision that forbids publishing. mark must not
// call back into the lifecycle. It takes the same lock as publish, so it
// waits for a publish that is under way and every later publish sees the
// mark: "may create" and "termination began" are decided at one point, and a
// PID file is never created after termination began (O1, G6). It only makes
// that decision; the file is removed later by end.
func (l *pidLifecycle) stop(mark func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.terminating = true
	if mark != nil {
		mark()
	}
}

// end begins termination (if stop did not already) and removes the
// registered PID file. It may be called any number of times from any
// goroutine; lapid returns the first result again.
func (l *pidLifecycle) end() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.terminating = true
	if l.pf == nil {
		return nil
	}
	return l.pf.Remove()
}
