package sigtap

// This file tests the notification mailbox (docs/SPEC.md §4.2) in-process,
// without signals or I/O.

import (
	"testing"
	"time"
)

var base = time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }

func mustTake(t *testing.T, m *mailbox) notification {
	t.Helper()
	n, ok := m.take()
	if !ok {
		t.Fatal("take: nothing pending")
	}
	return n
}

func TestMailboxReplacesPendingOfSameSignal(t *testing.T) {
	m := newMailbox()
	m.Put("USR1", at(1))
	m.Put("USR1", at(2))
	m.Put("USR1", at(3))
	if got := m.outstanding(); got != 1 {
		t.Fatalf("outstanding = %d, want 1", got)
	}
	n := mustTake(t, m)
	if n.name != "USR1" || !n.at.Equal(at(3)) {
		t.Fatalf("took %+v, want USR1 at the last reception time", n)
	}
	m.done()
	if _, ok := m.take(); ok {
		t.Fatal("a replaced notification must not be delivered again")
	}
}

func TestMailboxKeepsSignalsIndependent(t *testing.T) {
	m := newMailbox()
	m.Put("USR2", at(1))
	for i := 2; i <= 5; i++ {
		m.Put("USR1", at(i))
	}
	if got := m.outstanding(); got != 2 {
		t.Fatalf("outstanding = %d, want 2", got)
	}
	first := mustTake(t, m)
	m.done()
	second := mustTake(t, m)
	m.done()
	if first.name != "USR2" || !first.at.Equal(at(1)) {
		t.Fatalf("first = %+v, want USR2 at 1", first)
	}
	if second.name != "USR1" || !second.at.Equal(at(5)) {
		t.Fatalf("second = %+v, want USR1 at 5", second)
	}
}

func TestMailboxTakesOldestFirst(t *testing.T) {
	m := newMailbox()
	m.Put("USR1", at(1))
	m.Put("USR2", at(2))
	if n := mustTake(t, m); n.name != "USR1" {
		t.Fatalf("first = %+v, want USR1", n)
	}
	m.done()
	if n := mustTake(t, m); n.name != "USR2" {
		t.Fatalf("second = %+v, want USR2", n)
	}
	m.done()

	// Replacing a signal moves it to its new reception time.
	m.Put("USR1", at(1))
	m.Put("USR2", at(2))
	m.Put("USR1", at(3))
	if n := mustTake(t, m); n.name != "USR2" {
		t.Fatalf("first after replacement = %+v, want USR2", n)
	}
	m.done()
	if n := mustTake(t, m); n.name != "USR1" || !n.at.Equal(at(3)) {
		t.Fatalf("second after replacement = %+v, want USR1 at 3", n)
	}
}

func TestMailboxBreaksTimestampTiesByName(t *testing.T) {
	m := newMailbox()
	m.Put("USR2", at(1))
	m.Put("USR1", at(1))
	if n := mustTake(t, m); n.name != "USR1" {
		t.Fatalf("first = %+v, want USR1", n)
	}
}

func TestMailboxDoesNotModifyInFlight(t *testing.T) {
	m := newMailbox()
	m.Put("USR1", at(1))
	inFlight := mustTake(t, m)

	m.Put("USR1", at(2))
	m.Put("USR1", at(3))
	if inFlight.name != "USR1" || !inFlight.at.Equal(at(1)) {
		t.Fatalf("in-flight notification changed: %+v", inFlight)
	}
	if got := m.outstanding(); got != 2 {
		t.Fatalf("outstanding = %d, want 2 (in flight + pending)", got)
	}
	m.done()
	next := mustTake(t, m)
	if !next.at.Equal(at(3)) {
		t.Fatalf("pending notification = %+v, want the last reception", next)
	}
}

func TestMailboxOutstandingIsBounded(t *testing.T) {
	m := newMailbox()
	m.Put("USR1", at(0))
	mustTake(t, m) // in flight
	for i := 1; i <= 1000; i++ {
		m.Put("USR1", at(i))
		m.Put("USR2", at(i))
		if got := m.outstanding(); got > 3 {
			t.Fatalf("outstanding = %d after %d puts, want at most 1 + 2", got, 2*i)
		}
	}
	if got := m.outstanding(); got != 3 {
		t.Fatalf("outstanding = %d, want 3", got)
	}
}

func TestMailboxPutNeverBlocks(t *testing.T) {
	m := newMailbox()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 10000; i++ {
			m.Put("USR1", at(i))
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Put blocked while nobody consumed notifications")
	}
}

func TestMailboxNextWaitsForPut(t *testing.T) {
	m := newMailbox()
	got := make(chan notification, 1)
	go func() {
		n, ok := m.next(nil)
		if ok {
			got <- n
		}
	}()
	select {
	case n := <-got:
		t.Fatalf("next returned %+v before any Put", n)
	default:
	}
	m.Put("USR2", at(7))
	select {
	case n := <-got:
		if n.name != "USR2" || !n.at.Equal(at(7)) {
			t.Fatalf("next = %+v", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("next did not return after Put")
	}
}

func TestMailboxNextStops(t *testing.T) {
	m := newMailbox()
	stop := make(chan struct{})
	result := make(chan bool, 1)
	go func() {
		_, ok := m.next(stop)
		result <- ok
	}()
	close(stop)
	select {
	case ok := <-result:
		if ok {
			t.Fatal("next returned a notification after stop")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("next ignored stop")
	}
}
