//go:build unix

package sigtap

// This file holds the subprocess scenarios of docs/SPEC.md §9. They do not use
// t.Parallel: each one starts a process and waits only on observable state.

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBasicSignalsAreWrittenOnePerSend(t *testing.T) {
	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1", "SIGUSR2"}, recv: true})
	waitPidfile(t, p, pid)

	// Each send is followed by reading its line, so nothing coalesces.
	t1 := p.sendRecv(syscall.SIGUSR1, "USR1")
	rec := parseSignalLine(t, p.stdout.next())
	if rec.name != "USR1" || !rec.at.Equal(t1) {
		t.Fatalf("got %+v, want USR1 at %v", rec, t1)
	}

	t2 := p.sendRecv(syscall.SIGUSR2, "USR2")
	rec = parseSignalLine(t, p.stdout.next())
	if rec.name != "USR2" || !rec.at.Equal(t2) {
		t.Fatalf("got %+v, want USR2 at %v", rec, t2)
	}

	t3 := p.sendRecv(syscall.SIGUSR1, "USR1")
	rec = parseSignalLine(t, p.stdout.next())
	if rec.name != "USR1" || !rec.at.Equal(t3) || !t3.After(t1) {
		t.Fatalf("got %+v, want a new USR1 at %v", rec, t3)
	}
	if !strings.HasPrefix(rec.raw, `{"event":"signal","timestamp":"`) {
		t.Fatalf("unexpected field order: %q", rec.raw)
	}

	p.kill(syscall.SIGTERM)
	p.expectSignaled(syscall.SIGTERM)
	if exists(pid) {
		t.Fatal("pidfile was not removed")
	}
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("unexpected extra output: %q", rest)
	}
}

func TestUnsubscribedSignalDoesNotTerminate(t *testing.T) {
	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1"}, recv: true})
	waitPidfile(t, p, pid)

	// USR2 is not subscribed; Go ignores it (docs/SPEC.md §5.1), and the
	// process keeps working: a later USR1 still produces a line.
	p.kill(syscall.SIGUSR2)
	p.sendRecv(syscall.SIGUSR1, "USR1")
	if rec := parseSignalLine(t, p.stdout.next()); rec.name != "USR1" {
		t.Fatalf("got %+v", rec)
	}
}

func TestCoalescingKeepsLastReceptionTime(t *testing.T) {
	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1", "USR2"}, gate: "pending", recv: true})
	waitPidfile(t, p, pid)

	// The writer is held before it takes anything, so every USR1 lands in the
	// single pending slot.
	var last time.Time
	for i := 0; i < 3; i++ {
		last = p.sendRecv(syscall.SIGUSR1, "USR1")
	}
	p.openGate(8)
	rec := parseSignalLine(t, p.stdout.next())
	if rec.name != "USR1" || !rec.at.Equal(last) {
		t.Fatalf("got %+v, want one USR1 with the last reception time %v", rec, last)
	}

	// A probe shows that no second USR1 record follows.
	p.sendRecv(syscall.SIGUSR2, "USR2")
	if next := parseSignalLine(t, p.stdout.next()); next.name != "USR2" {
		t.Fatalf("got %+v after the coalesced record, want the USR2 probe", next)
	}
}

func TestPendingSignalsAreIndependentAndOrderedOldestFirst(t *testing.T) {
	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1", "USR2"}, gate: "pending", recv: true})
	waitPidfile(t, p, pid)

	usr2 := p.sendRecv(syscall.SIGUSR2, "USR2")
	var lastUSR1 time.Time
	for i := 0; i < 4; i++ {
		lastUSR1 = p.sendRecv(syscall.SIGUSR1, "USR1")
	}
	p.openGate(8)

	first := parseSignalLine(t, p.stdout.next())
	second := parseSignalLine(t, p.stdout.next())
	if first.name != "USR2" || !first.at.Equal(usr2) {
		t.Fatalf("first = %+v, want the older USR2 at %v", first, usr2)
	}
	if second.name != "USR1" || !second.at.Equal(lastUSR1) {
		t.Fatalf("second = %+v, want USR1 at %v", second, lastUSR1)
	}

	p.sendRecv(syscall.SIGUSR1, "USR1")
	if next := parseSignalLine(t, p.stdout.next()); next.name != "USR1" || !next.at.After(lastUSR1) {
		t.Fatalf("got %+v after the two records, want only the new USR1", next)
	}
}

func TestInFlightNotificationIsNotModified(t *testing.T) {
	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1", "USR2"}, gate: "inflight", recv: true, take: true})
	waitPidfile(t, p, pid)

	first := p.sendRecv(syscall.SIGUSR1, "USR1")
	// The writer has captured the first notification and is held before
	// writing it.
	if name, at := parseReport(t, p.take.next()); name != "USR1" || !at.Equal(first) {
		t.Fatalf("writer took %s at %v, want USR1 at %v", name, at, first)
	}
	p.sendRecv(syscall.SIGUSR1, "USR1")
	last := p.sendRecv(syscall.SIGUSR1, "USR1")

	p.openGate(8)
	a := parseSignalLine(t, p.stdout.next())
	b := parseSignalLine(t, p.stdout.next())
	if a.name != "USR1" || !a.at.Equal(first) {
		t.Fatalf("in-flight record = %+v, want the original timestamp %v", a, first)
	}
	if b.name != "USR1" || !b.at.Equal(last) {
		t.Fatalf("pending record = %+v, want the last reception %v", b, last)
	}

	p.sendRecv(syscall.SIGUSR2, "USR2")
	if next := parseSignalLine(t, p.stdout.next()); next.name != "USR2" {
		t.Fatalf("got %+v, want only the USR2 probe after the two records", next)
	}
}

func TestStartupFailureWritesNothingToStdout(t *testing.T) {
	pid := pidfilePath(t)
	if err := os.WriteFile(pid, []byte("existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The hook delivers USR1 after the receiver has started and before the
	// pidfile is created, so a notification is pending when Create fails.
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1"}, inject: true, recv: true})

	p.expectExited(2)
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("startup failure wrote to stdout: %q", rest)
	}
	if got, _ := os.ReadFile(pid); string(got) != "existing\n" {
		t.Fatalf("existing file was modified: %q", got)
	}
	if !strings.HasPrefix(p.stderr.String(), "sigtap: ") {
		t.Fatalf("stderr = %q, want a diagnostic", p.stderr.String())
	}
	// The injected reception really happened.
	if name, _ := parseReport(t, p.recv.next()); name != "USR1" {
		t.Fatalf("injected reception = %q", name)
	}
}

func TestStartupReceptionIsWrittenAfterPidfile(t *testing.T) {
	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1"}, inject: true, recv: true})
	waitPidfile(t, p, pid)

	// The notification received before the pidfile existed is held and then
	// written once the writer starts (docs/SPEC.md §5.1 step 6).
	name, at := parseReport(t, p.recv.next())
	rec := parseSignalLine(t, p.stdout.next())
	if rec.name != name || !rec.at.Equal(at) {
		t.Fatalf("got %+v, want %s at %v", rec, name, at)
	}
}

func TestTerminationSignalsWhileWriteIsBlocked(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		name string
	}{
		{syscall.SIGTERM, "TERM"},
		{syscall.SIGINT, "INT"},
		{syscall.SIGHUP, "HUP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pid := pidfilePath(t)
			ev := newEventsPipe(t)
			p := start(t, procOpts{
				args:   []string{"--pidfile", pid, "--events-fd", "3", "USR1"},
				gate:   "inflight",
				take:   true,
				events: ev,
			})
			ready := parseEvent(t, p.events.next())
			if ready.Event != "ready" {
				t.Fatalf("first event = %+v", ready)
			}
			waitPidfile(t, p, pid)

			p.kill(syscall.SIGUSR1)
			p.take.next() // the writer holds the notification and never writes it

			p.kill(tc.sig)
			p.expectSignaled(tc.sig)

			if exists(pid) {
				t.Fatal("pidfile was not removed")
			}
			if rest := p.stdout.rest(); len(rest) != 0 {
				t.Fatalf("unexpected stdout after termination: %q", rest)
			}
			rest := p.events.rest()
			if len(rest) != 1 {
				t.Fatalf("events after ready = %q, want exactly shutdown", rest)
			}
			sd := parseEvent(t, rest[0])
			if sd.Event != "shutdown" || sd.Reason != "signal" || sd.Signal != tc.name {
				t.Fatalf("shutdown = %+v", sd)
			}
			if strings.Contains(rest[0], `"pid"`) || strings.Contains(rest[0], `"signals"`) {
				t.Fatalf("shutdown carries unexpected fields: %q", rest[0])
			}
		})
	}
}

func TestIgnoredSIGHUPStaysIgnored(t *testing.T) {
	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1"}, recv: true, ignoreHUP: true})
	waitPidfile(t, p, pid)

	// C4.1: a signal ignored at startup stays ignored, so SIGHUP must not end
	// the process; a later USR1 still produces a line.
	p.kill(syscall.SIGHUP)
	p.sendRecv(syscall.SIGUSR1, "USR1")
	if rec := parseSignalLine(t, p.stdout.next()); rec.name != "USR1" {
		t.Fatalf("got %+v", rec)
	}
	if !p.running() {
		t.Fatal("process exited after an ignored SIGHUP")
	}
	p.kill(syscall.SIGTERM)
	p.expectSignaled(syscall.SIGTERM)
}

func TestBrokenPipeExitsZero(t *testing.T) {
	pid := pidfilePath(t)
	ev := newEventsPipe(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, recv: true})
	if got := parseEvent(t, p.events.next()); got.Event != "ready" {
		t.Fatalf("first event = %+v", got)
	}
	waitPidfile(t, p, pid)

	if err := p.stdoutR.Close(); err != nil { // the reader goes away
		t.Fatal(err)
	}
	p.kill(syscall.SIGUSR1)

	p.expectExited(0)
	if exists(pid) {
		t.Fatal("pidfile was not removed")
	}
	rest := p.events.rest()
	if len(rest) != 1 {
		t.Fatalf("events after ready = %q", rest)
	}
	if sd := parseEvent(t, rest[0]); sd.Event != "shutdown" || sd.Reason != "broken-pipe" || sd.Signal != "" {
		t.Fatalf("shutdown = %+v", sd)
	}
}

func TestStdoutWriteErrorExitsOne(t *testing.T) {
	// /dev/full makes every write fail with ENOSPC, which is not a broken pipe.
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("/dev/full is not available: %v", err)
	}
	defer full.Close()

	pid := pidfilePath(t)
	ev := newEventsPipe(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, recv: true, stdout: full})
	if got := parseEvent(t, p.events.next()); got.Event != "ready" {
		t.Fatalf("first event = %+v", got)
	}
	waitPidfile(t, p, pid)
	p.kill(syscall.SIGUSR1)

	p.expectExited(1)
	if exists(pid) {
		t.Fatal("pidfile was not removed")
	}
	rest := p.events.rest()
	if len(rest) != 1 {
		t.Fatalf("events after ready = %q", rest)
	}
	if sd := parseEvent(t, rest[0]); sd.Event != "shutdown" || sd.Reason != "io-error" {
		t.Fatalf("shutdown = %+v", sd)
	}
	if !strings.Contains(p.stderr.String(), "sigtap: ") {
		t.Fatalf("stderr = %q, want a diagnostic", p.stderr.String())
	}
}

func TestReadyEvent(t *testing.T) {
	pid := pidfilePath(t)
	ev := newEventsPipe(t)
	p := start(t, procOpts{args: []string{"--events-fd=3", "--pidfile", pid, "SIGUSR2", "USR1"}, events: ev})

	line := p.events.next()
	ready := parseEvent(t, line)
	if ready.Event != "ready" || ready.PID == nil || *ready.PID != p.pid() {
		t.Fatalf("ready = %+v, want pid %d", ready, p.pid())
	}
	if !reflect.DeepEqual(ready.Signals, []string{"USR2", "USR1"}) {
		t.Fatalf("signals = %v", ready.Signals)
	}
	if !strings.HasPrefix(line, `{"event":"ready","timestamp":"`) || !strings.HasSuffix(line, `,"pid":`+strconv.Itoa(p.pid())+`,"signals":["USR2","USR1"]}`) {
		t.Fatalf("unexpected ready encoding: %q", line)
	}
	// ready is written after the pidfile exists (docs/SPEC.md §5.1).
	data, err := os.ReadFile(pid)
	if err != nil || string(data) != strconv.Itoa(p.pid())+"\n" {
		t.Fatalf("pidfile after ready: %q, %v", data, err)
	}
	info, err := os.Stat(pid)
	if err != nil || info.Mode().Perm()&0o600 != 0o600 {
		t.Fatalf("pidfile mode: %v, %v", info, err)
	}

	p.kill(syscall.SIGTERM)
	p.expectSignaled(syscall.SIGTERM)
}

func TestReadyEventWithoutPidfile(t *testing.T) {
	ev := newEventsPipe(t)
	p := start(t, procOpts{args: []string{"--events-fd", "3", "USR1"}, events: ev, recv: true})
	if got := parseEvent(t, p.events.next()); got.Event != "ready" {
		t.Fatalf("first event = %+v", got)
	}
	p.sendRecv(syscall.SIGUSR1, "USR1")
	if rec := parseSignalLine(t, p.stdout.next()); rec.name != "USR1" {
		t.Fatalf("got %+v", rec)
	}
}

func TestBlockedEventsFDDoesNotStopTheMainOutput(t *testing.T) {
	pid := pidfilePath(t)
	ev := newEventsPipe(t)
	ev.fill(t) // the ready event cannot be written: EAGAIN
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, recv: true, noPump: true})
	waitPidfile(t, p, pid)

	p.sendRecv(syscall.SIGUSR1, "USR1")
	if rec := parseSignalLine(t, p.stdout.next()); rec.name != "USR1" {
		t.Fatalf("got %+v", rec)
	}
	waitFor(t, "the events warning", func() bool { return strings.Contains(p.stderr.String(), "events-fd") })

	p.kill(syscall.SIGTERM)
	p.expectSignaled(syscall.SIGTERM)
	if n := strings.Count(p.stderr.String(), "events-fd"); n != 1 {
		t.Fatalf("stderr has %d events-fd warnings, want exactly 1: %q", n, p.stderr.String())
	}
	if exists(pid) {
		t.Fatal("pidfile was not removed")
	}
}

func TestEventsFDClosedReaderDisablesEvents(t *testing.T) {
	pid := pidfilePath(t)
	ev := newEventsPipe(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, recv: true})
	if got := parseEvent(t, p.events.next()); got.Event != "ready" {
		t.Fatalf("first event = %+v", got)
	}
	waitPidfile(t, p, pid)
	ev.read.Close() // EPIPE on the next event write (SIGPIPE is not fatal)

	p.kill(syscall.SIGTERM)
	// The shutdown event fails with EPIPE; the exit is still by SIGTERM.
	p.expectSignaled(syscall.SIGTERM)
	if exists(pid) {
		t.Fatal("pidfile was not removed")
	}
}

func TestEventsFDValidation(t *testing.T) {
	regular, err := os.Create(filepath.Join(t.TempDir(), "regular"))
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Close()

	blockingR, blockingW := newPipe(t)
	blocking := os.NewFile(uintptr(blockingW), "blocking-w")
	defer blocking.Close()
	defer syscall.Close(blockingR)

	readOnly := newEventsPipe(t)

	cases := []struct {
		name  string
		args  []string
		extra []*os.File
	}{
		{"regular file", []string{"--events-fd", "3"}, []*os.File{regular}},
		{"blocking pipe", []string{"--events-fd", "3"}, []*os.File{blocking}},
		{"read end of a pipe", []string{"--events-fd", "3"}, []*os.File{readOnly.read}},
		{"descriptor not open", []string{"--events-fd", "9"}, nil},
		{"below 3", []string{"--events-fd", "2"}, nil},
		{"non-numeric", []string{"--events-fd", "abc"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pid := pidfilePath(t)
			args := append(append([]string{"--pidfile", pid}, tc.args...), "USR1")
			p := start(t, procOpts{args: args, extra: tc.extra})
			p.expectExited(2)
			if exists(pid) {
				t.Fatal("pidfile was created by a failed validation")
			}
			if rest := p.stdout.rest(); len(rest) != 0 {
				t.Fatalf("stdout = %q, want empty", rest)
			}
			if !strings.HasPrefix(p.stderr.String(), "sigtap: ") {
				t.Fatalf("stderr = %q, want a diagnostic", p.stderr.String())
			}
		})
	}
}

func TestEventsFDDoesNotChangeCallerFlags(t *testing.T) {
	ev := newEventsPipe(t)
	// A second descriptor on the same open file description lets the test see
	// the flags the caller's descriptor ends up with.
	syscall.ForkLock.RLock()
	shared, err := syscall.Dup(ev.wfd)
	if err == nil {
		syscall.CloseOnExec(shared)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(shared)

	p := start(t, procOpts{args: []string{"--events-fd", "3", "USR1"}, events: ev})
	if got := parseEvent(t, p.events.next()); got.Event != "ready" {
		t.Fatalf("first event = %+v", got)
	}
	getfl := func() int {
		flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(shared), syscall.F_GETFL, 0)
		if errno != 0 {
			t.Fatal(errno)
		}
		return int(flags)
	}
	if getfl()&syscall.O_NONBLOCK == 0 {
		t.Fatal("O_NONBLOCK was cleared on the caller's open file description")
	}
	p.kill(syscall.SIGTERM)
	p.expectSignaled(syscall.SIGTERM)
	if getfl()&syscall.O_NONBLOCK == 0 {
		t.Fatal("O_NONBLOCK was cleared on the caller's open file description")
	}
}
