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
	// Each case is built so that it fails only at the check named by want:
	// the earlier checks (type, access mode, O_NONBLOCK) must pass for it.
	// os.File values are created while the descriptor is blocking and made
	// non-blocking afterwards, so os/exec does not reset the mode.
	regularPath := filepath.Join(t.TempDir(), "regular")
	regular, err := os.OpenFile(regularPath, os.O_WRONLY|os.O_CREATE|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Close()

	blockingR, blockingW := newPipe(t)
	blocking := os.NewFile(uintptr(blockingW), "blocking-w")
	defer blocking.Close()
	defer syscall.Close(blockingR)

	readR, readW := newPipe(t)
	readEnd := os.NewFile(uintptr(readR), "nonblocking-r")
	defer readEnd.Close()
	defer syscall.Close(readW)
	if err := syscall.SetNonblock(readR, true); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		args  []string
		extra []*os.File
		want  string // stderr substring of the intended check
	}{
		{"regular file", []string{"--events-fd", "3"}, []*os.File{regular}, "not a FIFO or socket"},
		{"read end of a non-blocking pipe", []string{"--events-fd", "3"}, []*os.File{readEnd}, "not writable"},
		{"blocking pipe write end", []string{"--events-fd", "3"}, []*os.File{blocking}, "O_NONBLOCK is not set"},
		{"descriptor not open", []string{"--events-fd", "200"}, nil, "bad file descriptor"},
		{"below 3", []string{"--events-fd", "2"}, nil, ">= 3"},
		{"non-numeric", []string{"--events-fd", "abc"}, nil, "must be a decimal integer, got"},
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
			if got := p.stderr.String(); !strings.HasPrefix(got, "sigtap: ") || !strings.Contains(got, tc.want) {
				t.Fatalf("stderr = %q, want a diagnostic containing %q", got, tc.want)
			}
			if tc.name == "non-numeric" && strings.Contains(p.stderr.String(), ">= 3") {
				t.Fatalf("stderr = %q, the non-numeric message must differ from the range one", p.stderr.String())
			}
		})
	}
}

func TestEventsFDAboveCIntIsRejectedBeforeAnySyscall(t *testing.T) {
	// The child's pipe is fd 3. 1<<32 + 3 has the same low 32 bits, which the
	// kernel would use if the value reached a system call unchecked.
	ev := newEventsPipe(t)
	p := start(t, procOpts{args: []string{"--events-fd", "4294967299", "USR1"}, events: ev})

	p.expectExited(2)
	if !strings.Contains(p.stderr.String(), "--events-fd") || !strings.Contains(p.stderr.String(), "out of range") {
		t.Fatalf("stderr = %q, want an out of range diagnostic for --events-fd", p.stderr.String())
	}
	if rest := p.events.rest(); len(rest) != 0 {
		t.Fatalf("events = %q, want nothing on the pipe", rest)
	}
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("stdout = %q, want empty", rest)
	}
}

func TestEventsFDDoesNotChangeCallerFlags(t *testing.T) {
	// FD_CLOEXEC on the caller's descriptor is per descriptor and is checked
	// in-process by TestOpenEventsFDSetsCloexecOnCallersDescriptor; here the
	// shared status flags (O_NONBLOCK) must stay as the caller set them.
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

func TestWriterDiscardsPendingNotificationAfterTermination(t *testing.T) {
	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1"}, gate: "pending", recv: true})
	waitPidfile(t, p, pid)

	// The writer is held before it takes anything, so USR1 stays pending.
	p.sendRecv(syscall.SIGUSR1, "USR1")
	p.kill(syscall.SIGTERM)
	// The pidfile is removed after termination has begun (docs/SPEC.md §5.2).
	waitFor(t, "pidfile removal", func() bool { return !exists(pid) })
	p.openGate(8)

	// Depending on timing the process is already gone or the writer runs
	// first; in both cases the pending notification must not be written.
	p.expectSignaled(syscall.SIGTERM)
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("stdout after termination = %q, want no record", rest)
	}
}

func TestPidfileFailureIgnoresLateTermination(t *testing.T) {
	pid := pidfilePath(t)
	if err := os.WriteFile(pid, []byte("existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ev := newEventsPipe(t)
	// SIGTERM is delivered after Create failed and is processed by the
	// watcher before the diagnostics are flushed and the process exits.
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, termSelf: "pidfile-failure"})

	p.expectExited(2)
	if rest := p.events.rest(); len(rest) != 0 {
		t.Fatalf("events = %q, want none (no ready, no shutdown)", rest)
	}
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("stdout = %q, want empty", rest)
	}
	if got, _ := os.ReadFile(pid); string(got) != "existing\n" {
		t.Fatalf("existing file was modified: %q", got)
	}
}

func TestPidfileFailureLosesToEarlierTermination(t *testing.T) {
	pid := pidfilePath(t)
	if err := os.WriteFile(pid, []byte("existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ev := newEventsPipe(t)
	// SIGTERM is delivered after Create failed and is fully handled by the
	// watcher before the failure path claims the exit, so the signal decides
	// the outcome: re-raised, not exit status 2.
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, termSelf: "pidfile-create-failure"})

	p.expectSignaled(syscall.SIGTERM)
	rest := p.events.rest()
	if len(rest) != 1 {
		t.Fatalf("events = %q, want exactly shutdown (no ready)", rest)
	}
	if sd := parseEvent(t, rest[0]); sd.Event != "shutdown" || sd.Reason != "signal" || sd.Signal != "TERM" {
		t.Fatalf("shutdown = %+v", sd)
	}
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("stdout = %q, want empty", rest)
	}
	if got, _ := os.ReadFile(pid); string(got) != "existing\n" {
		t.Fatalf("existing file was modified or removed: %q", got)
	}
}

func TestTerminationDuringStartupCreatesNoPidfile(t *testing.T) {
	pid := pidfilePath(t)
	ev := newEventsPipe(t)
	// SIGTERM is delivered after the receiver started and before the pidfile
	// is created; the hook returns once the termination cleanup has run.
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, termSelf: "startup"})

	p.expectSignaled(syscall.SIGTERM)
	if exists(pid) {
		t.Fatal("pidfile exists after termination during startup")
	}
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("stdout = %q, want empty", rest)
	}
	rest := p.events.rest()
	if len(rest) != 1 {
		t.Fatalf("events = %q, want exactly shutdown (no ready)", rest)
	}
	if sd := parseEvent(t, rest[0]); sd.Event != "shutdown" || sd.Reason != "signal" || sd.Signal != "TERM" {
		t.Fatalf("shutdown = %+v", sd)
	}
}

func TestPidfileIsNotCreatedOnceTerminationBegan(t *testing.T) {
	pid := pidfilePath(t)
	ev := newEventsPipe(t)
	// SIGTERM arrives during startup and the exit path is held right after it
	// decided that termination began, before the shutdown event is written.
	// Startup carries on in that window and reaches the pidfile step.
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, termSelf: "hold-finish", gate: "finish", report: true})

	if got := p.report.next(); got != "publish-returned" {
		t.Fatalf("report = %q, want publish-returned", got)
	}
	// The exit path is still held, so this is the state a reader sees while
	// termination is under way.
	if exists(pid) {
		t.Fatal("pidfile exists although termination began before it was created")
	}
	p.openGate(1)

	p.expectSignaled(syscall.SIGTERM)
	if exists(pid) {
		t.Fatal("pidfile exists after termination")
	}
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("stdout = %q, want empty", rest)
	}
	rest := p.events.rest()
	if len(rest) != 1 {
		t.Fatalf("events = %q, want exactly shutdown (no ready)", rest)
	}
	if sd := parseEvent(t, rest[0]); sd.Event != "shutdown" || sd.Reason != "signal" || sd.Signal != "TERM" {
		t.Fatalf("shutdown = %+v", sd)
	}
}

func TestPidfileIsNotPublishedAfterTerminationBeganUnderLock(t *testing.T) {
	pid := pidfilePath(t)
	ev := newEventsPipe(t)
	// SIGTERM arrives during startup and the exit path is held right after it
	// recorded that termination began. Startup carries on and reaches the
	// pidfile step in that window; a watcher must not see the pidfile while
	// termination is under way, which is when readiness would be observed.
	p := start(t, procOpts{args: []string{"--pidfile", pid, "--events-fd", "3", "USR1"}, events: ev, termSelf: "hold-ending", gate: "finish", report: true})

	if got := p.report.next(); got != "publish-entered" {
		t.Fatalf("report = %q, want publish-entered", got)
	}
	// "publish-blocked" means the publish step waits for the exit path's
	// critical section; "publish-returned" means it got through the window.
	got := p.report.next()
	if exists(pid) {
		t.Fatal("pidfile exists although termination began before it was created")
	}
	if got != "publish-blocked" {
		t.Fatalf("report = %q, want publish-blocked (publish must not run once termination began)", got)
	}
	p.openGate(1)

	p.expectSignaled(syscall.SIGTERM)
	if exists(pid) {
		t.Fatal("pidfile exists after termination")
	}
	if rest := p.stdout.rest(); len(rest) != 0 {
		t.Fatalf("stdout = %q, want empty", rest)
	}
	rest := p.events.rest()
	if len(rest) != 1 {
		t.Fatalf("events = %q, want exactly shutdown (no ready)", rest)
	}
	if sd := parseEvent(t, rest[0]); sd.Event != "shutdown" || sd.Reason != "signal" || sd.Signal != "TERM" {
		t.Fatalf("shutdown = %+v", sd)
	}
}

func TestTerminationWhileStdoutWriteIsReallyBlocked(t *testing.T) {
	// Stdout is a pipe filled to capacity with nobody reading, so the writer's
	// write(2) blocks for good. It is filled with O_NONBLOCK set, which is
	// cleared before the child starts.
	r, w := newPipe(t)
	if err := syscall.SetNonblock(w, true); err != nil {
		t.Fatal(err)
	}
	fillPipe(t, w)
	if err := syscall.SetNonblock(w, false); err != nil {
		t.Fatal(err)
	}
	rf, wf := os.NewFile(uintptr(r), "stdout-r"), os.NewFile(uintptr(w), "stdout-w")
	t.Cleanup(func() { rf.Close(); wf.Close() })

	pid := pidfilePath(t)
	p := start(t, procOpts{args: []string{"--pidfile", pid, "USR1"}, take: true, stdout: wf})
	waitPidfile(t, p, pid)

	p.kill(syscall.SIGUSR1)
	p.take.next() // the writer took it and is writing (or about to); it cannot finish
	p.kill(syscall.SIGTERM)

	p.expectSignaled(syscall.SIGTERM)
	if exists(pid) {
		t.Fatal("pidfile was not removed")
	}
}

func TestPreStartDiagnosticsExitWithTwoWhateverStderrIs(t *testing.T) {
	// Each failure is reported before the run has started. A closed stderr
	// reader must give EPIPE, not death by SIGPIPE, and a full stderr pipe must
	// not keep the process from exiting (interface spec C5, C6, G3).
	existing := pidfilePath(t)
	if err := os.WriteFile(existing, []byte("existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A regular file at fd 3 fails --events-fd validation deterministically.
	// (An fd number assumed to be unopened is not: the Go runtime may hold
	// descriptors of its own in the child, as it does on macOS.)
	regular, err := os.Create(filepath.Join(t.TempDir(), "regular"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { regular.Close() })
	failures := []struct {
		name  string
		args  []string
		extra []*os.File
	}{
		{"invalid argument", []string{"--invalid"}, nil},
		{"events-fd validation", []string{"--events-fd", "3", "USR1"}, []*os.File{regular}},
		{"pidfile exists", []string{"--pidfile", existing, "USR1"}, nil},
	}
	stderrs := []struct {
		name string
		open func(*testing.T) *os.File
	}{
		{"closed reader", closedReaderPipe},
		{"full pipe", fullPipe},
	}
	for _, f := range failures {
		for _, e := range stderrs {
			t.Run(f.name+"/"+e.name, func(t *testing.T) {
				p := start(t, procOpts{args: f.args, extra: f.extra, stderr: e.open(t)})
				p.expectExited(2)
				if rest := p.stdout.rest(); len(rest) != 0 {
					t.Fatalf("stdout = %q, want empty", rest)
				}
			})
		}
	}
}

func TestMetadataToClosedStdoutExitsZero(t *testing.T) {
	for _, arg := range []string{"--help", "--version", "--describe"} {
		t.Run(arg, func(t *testing.T) {
			p := start(t, procOpts{args: []string{arg}, stdout: closedReaderPipe(t)})
			p.expectExited(0)
		})
	}
}
