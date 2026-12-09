package sigtap

// This file holds the mailbox that decouples signal reception from writing to
// standard output (docs/SPEC.md §4.2). It is plain Go with no OS dependency.
//
// Per signal name there is at most one pending notification, and the writer
// owns at most one in-flight notification, so at most 1 + (number of signals)
// notifications are outstanding. Put never waits for the writer: that is what
// keeps reception running while the output is blocked.

import (
	"sync"
	"time"
)

// notification is one received signal and the time it was received.
type notification struct {
	name string
	at   time.Time
}

type mailbox struct {
	mu       sync.Mutex
	pending  map[string]time.Time
	inFlight bool

	// wake has capacity 1. Put sends after updating the slot, so a writer
	// that finds nothing pending is always woken by the Put that follows.
	wake chan struct{}
}

func newMailbox() *mailbox {
	return &mailbox{pending: make(map[string]time.Time), wake: make(chan struct{}, 1)}
}

// Put records that signal name was received at at. It replaces the pending
// notification of the same signal and never touches the in-flight one or the
// other signals' slots.
func (m *mailbox) Put(name string, at time.Time) {
	m.mu.Lock()
	m.pending[name] = at
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// take removes the pending notification with the oldest timestamp (ties are
// broken by name so the order is deterministic) and makes it the in-flight
// one. The caller must call done before taking again.
func (m *mailbox) take() (notification, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best notification
	found := false
	for name, at := range m.pending {
		if !found || at.Before(best.at) || (at.Equal(best.at) && name < best.name) {
			best = notification{name: name, at: at}
			found = true
		}
	}
	if !found {
		return notification{}, false
	}
	delete(m.pending, best.name)
	m.inFlight = true
	return best, true
}

// done ends the in-flight notification.
func (m *mailbox) done() {
	m.mu.Lock()
	m.inFlight = false
	m.mu.Unlock()
}

// outstanding returns the number of notifications not yet written: the
// pending ones plus the in-flight one.
func (m *mailbox) outstanding() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.pending)
	if m.inFlight {
		n++
	}
	return n
}

// next blocks until a notification can be taken, or returns false once stop
// is closed (a nil stop never fires).
func (m *mailbox) next(stop <-chan struct{}) (notification, bool) {
	for {
		if n, ok := m.take(); ok {
			return n, true
		}
		select {
		case <-m.wake:
		case <-stop:
			return notification{}, false
		}
	}
}
