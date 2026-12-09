//go:build unix

package sigtap

// This file holds the helpers that run the sigtap behavior in a subprocess
// (the test binary re-executed, see main_unix_test.go) and observe it only
// through its pipes, files, signals and exit status. Waits are bounded and are
// used only as failure deadlines; ordering comes from observable state.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const deadline = 15 * time.Second

// lineSource turns a stream into lines that tests consume one at a time.
type lineSource struct {
	t     *testing.T
	name  string
	ch    chan string
	check func(t *testing.T, line string)
}

func newLineSource(t *testing.T, name string, r io.Reader, check func(*testing.T, string)) *lineSource {
	s := &lineSource{t: t, name: name, ch: make(chan string, 4096), check: check}
	go func() {
		defer close(s.ch)
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			s.ch <- sc.Text()
		}
	}()
	return s
}

func (s *lineSource) next() string {
	s.t.Helper()
	select {
	case line, ok := <-s.ch:
		if !ok {
			s.t.Fatalf("%s: stream ended while waiting for a line", s.name)
		}
		if s.check != nil {
			s.check(s.t, line)
		}
		return line
	case <-time.After(deadline):
		s.t.Fatalf("%s: no line within %v", s.name, deadline)
	}
	return ""
}

// rest returns every remaining line up to EOF.
func (s *lineSource) rest() []string {
	s.t.Helper()
	var lines []string
	timeout := time.After(deadline)
	for {
		select {
		case line, ok := <-s.ch:
			if !ok {
				return lines
			}
			if s.check != nil {
				s.check(s.t, line)
			}
			lines = append(lines, line)
		case <-timeout:
			s.t.Fatalf("%s: no EOF within %v", s.name, deadline)
		}
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Primary output must contain only signal records (docs/SPEC.md §4.1).
var signalLine = regexp.MustCompile(`^\{"event":"signal","timestamp":"([^"]+)","signal":"(USR1|USR2)"\}$`)

func checkSignalLine(t *testing.T, line string) {
	t.Helper()
	if !signalLine.MatchString(line) {
		t.Errorf("standard output carries something other than a signal record: %q", line)
	}
}

type signalRecordOut struct {
	name string
	at   time.Time
	raw  string
}

func parseSignalLine(t *testing.T, line string) signalRecordOut {
	t.Helper()
	m := signalLine.FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("not a signal record: %q", line)
	}
	ts, err := time.Parse(time.RFC3339Nano, m[1])
	if err != nil {
		t.Fatalf("bad timestamp in %q: %v", line, err)
	}
	if !strings.HasSuffix(m[1], "Z") {
		t.Fatalf("timestamp is not UTC: %q", line)
	}
	return signalRecordOut{name: m[2], at: ts, raw: line}
}

// parseReport parses "NAME TIMESTAMP" lines written by the test hooks.
func parseReport(t *testing.T, line string) (string, time.Time) {
	t.Helper()
	name, ts, ok := strings.Cut(line, " ")
	if !ok {
		t.Fatalf("bad report line %q", line)
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		t.Fatalf("bad report timestamp %q: %v", line, err)
	}
	return name, at
}

func mkfifo(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// newPipe returns a pipe whose descriptors are close-on-exec in this process.
func newPipe(t *testing.T) (r, w int) {
	t.Helper()
	var fds [2]int
	syscall.ForkLock.RLock()
	err := syscall.Pipe(fds[:])
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	return fds[0], fds[1]
}

// eventsPipe is the events-fd the caller hands to sigtap: a pipe whose write
// end is O_NONBLOCK (docs/SPEC.md §6, interface spec O2.4).
type eventsPipe struct {
	read  *os.File
	write *os.File // passed as ExtraFiles[0], so fd 3 in the child
	wfd   int
}

func newEventsPipe(t *testing.T) *eventsPipe {
	t.Helper()
	r, w := newPipe(t)
	// The *os.File for the write end is created while the descriptor is still
	// blocking, so os/exec does not touch its mode; O_NONBLOCK is then set on
	// the shared open file description.
	// The read end is non-blocking too, so os.NewFile makes it pollable and
	// closing it really closes the descriptor even while a reader is waiting.
	if err := syscall.SetNonblock(r, true); err != nil {
		t.Fatal(err)
	}
	p := &eventsPipe{read: os.NewFile(uintptr(r), "events-r"), write: os.NewFile(uintptr(w), "events-w"), wfd: w}
	if err := syscall.SetNonblock(w, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.read.Close(); p.write.Close() })
	return p
}

// fill writes until the pipe returns EAGAIN, so the next event write fails.
func (p *eventsPipe) fill(t *testing.T) { fillPipe(t, p.wfd) }

// fillPipe fills the pipe write end wfd, which must be O_NONBLOCK, to capacity.
func fillPipe(t *testing.T, wfd int) {
	t.Helper()
	chunk := make([]byte, 4096)
	for size := len(chunk); size > 0; size /= 2 {
		for {
			_, err := syscall.Write(wfd, chunk[:size])
			if err == syscall.EAGAIN {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	// Single bytes cover a partially used last page.
	if _, err := syscall.Write(wfd, []byte{0}); err != syscall.EAGAIN {
		t.Fatalf("pipe is not full: %v", err)
	}
}

// closedReaderPipe returns the write end of a pipe whose read end is already
// closed, so every write to it fails with EPIPE (and raises SIGPIPE).
func closedReaderPipe(t *testing.T) *os.File {
	t.Helper()
	r, w := newPipe(t)
	if err := syscall.Close(r); err != nil {
		t.Fatal(err)
	}
	wf := os.NewFile(uintptr(w), "closed-reader-w")
	t.Cleanup(func() { wf.Close() })
	return wf
}

// fullPipe returns the write end of a blocking pipe that is filled to capacity
// with nobody reading, so the next write blocks for good. It is filled with
// O_NONBLOCK set, which is cleared before the child inherits it. The read end
// stays open until the test ends, so the write blocks instead of failing.
func fullPipe(t *testing.T) *os.File {
	t.Helper()
	r, w := newPipe(t)
	if err := syscall.SetNonblock(w, true); err != nil {
		t.Fatal(err)
	}
	fillPipe(t, w)
	if err := syscall.SetNonblock(w, false); err != nil {
		t.Fatal(err)
	}
	rf, wf := os.NewFile(uintptr(r), "full-r"), os.NewFile(uintptr(w), "full-w")
	t.Cleanup(func() { rf.Close(); wf.Close() })
	return wf
}

type procOpts struct {
	args      []string
	gate      string // "", "pending" or "inflight"
	recv      bool
	take      bool
	report    bool
	inject    bool
	termSelf  string // "startup", "hold-finish", "hold-ending", "pidfile-failure" or "pidfile-create-failure"
	events    *eventsPipe
	extra     []*os.File // ExtraFiles when events is nil (fd 3, 4, ...)
	ignoreHUP bool
	noClock   bool
	noPump    bool     // do not read the events pipe (keeps a filled pipe full)
	stdout    *os.File // replaces the stdout pipe; p.stdout is then nil
	stderr    *os.File // replaces the stderr buffer; p.stderr then stays empty
}

type proc struct {
	t       *testing.T
	cmd     *exec.Cmd
	stdout  *lineSource
	stdoutR *os.File
	stderr  *syncBuffer
	events  *lineSource
	recv    *lineSource
	take    *lineSource
	report  *lineSource
	gate    *os.File
	done    chan struct{}
	status  syscall.WaitStatus
}

// start runs the sigtap behavior in a subprocess and returns once it is
// running; it does not wait for readiness (see waitPidfile and waitReady).
func start(t *testing.T, o procOpts) *proc {
	t.Helper()
	if !eventsFDSupported && (o.events != nil || slices.ContainsFunc(o.args, func(a string) bool {
		return a == "--events-fd" || strings.HasPrefix(a, "--events-fd=")
	})) {
		t.Skip("--events-fd is not supported on this platform")
	}
	p := &proc{t: t, stderr: &syncBuffer{}, done: make(chan struct{})}

	env := append(os.Environ(), envMain+"=1")
	if !o.noClock {
		env = append(env, envClock+"=step")
	}
	var fifoFiles []*os.File
	openParent := func(path string) *os.File {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		fifoFiles = append(fifoFiles, f)
		return f
	}
	if o.gate != "" {
		path := mkfifo(t)
		p.gate = openParent(path)
		env = append(env, envGate+"="+path, envPoint+"="+o.gate)
	}
	if o.recv {
		path := mkfifo(t)
		p.recv = newLineSource(t, "recv", openParent(path), nil)
		env = append(env, envRecv+"="+path)
	}
	if o.take {
		path := mkfifo(t)
		p.take = newLineSource(t, "take", openParent(path), nil)
		env = append(env, envTake+"="+path)
	}
	if o.report {
		path := mkfifo(t)
		p.report = newLineSource(t, "report", openParent(path), nil)
		env = append(env, envReport+"="+path)
	}
	if o.inject {
		env = append(env, envInject+"=1")
	}
	if o.termSelf != "" {
		env = append(env, envTerm+"="+o.termSelf)
	}

	if o.ignoreHUP {
		// Ignored dispositions are inherited across exec.
		p.cmd = exec.Command("sh", append([]string{"-c", `trap '' HUP; exec "$0" "$@"`, os.Args[0]}, o.args...)...)
	} else {
		p.cmd = exec.Command(os.Args[0], o.args...)
	}
	p.cmd.Env = env
	if o.stderr != nil {
		p.cmd.Stderr = o.stderr
	} else {
		p.cmd.Stderr = p.stderr
	}

	var pr, pw *os.File
	if o.stdout != nil {
		p.cmd.Stdout = o.stdout
	} else {
		var err error
		if pr, pw, err = os.Pipe(); err != nil {
			t.Fatal(err)
		}
		p.stdoutR = pr
		p.cmd.Stdout = pw
		p.stdout = newLineSource(t, "stdout", pr, checkSignalLine)
	}

	if o.events != nil {
		p.cmd.ExtraFiles = []*os.File{o.events.write}
		if !o.noPump {
			p.events = newLineSource(t, "events", o.events.read, nil)
		}
	} else {
		p.cmd.ExtraFiles = o.extra
	}

	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if pw != nil {
		pw.Close()
	}
	if o.events != nil {
		// Only the child keeps the write end, so the reader sees EOF at exit.
		o.events.write.Close()
	}
	go func() {
		err := p.cmd.Wait()
		if ee, ok := err.(*exec.ExitError); ok {
			p.status = ee.Sys().(syscall.WaitStatus)
		} else if err == nil {
			p.status = p.cmd.ProcessState.Sys().(syscall.WaitStatus)
		}
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			p.cmd.Process.Kill()
			<-p.done
		}
		if pr != nil {
			pr.Close()
		}
	})
	return p
}

func (p *proc) pid() int { return p.cmd.Process.Pid }

func (p *proc) kill(sig syscall.Signal) {
	p.t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		p.t.Fatalf("signal %v: %v", sig, err)
	}
}

// wait returns the wait status once the process has exited.
func (p *proc) wait() syscall.WaitStatus {
	p.t.Helper()
	select {
	case <-p.done:
		return p.status
	case <-time.After(deadline):
		p.t.Fatalf("process did not exit within %v; stderr: %q", deadline, p.stderr.String())
	}
	return 0
}

func (p *proc) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *proc) expectExited(code int) {
	p.t.Helper()
	st := p.wait()
	if !st.Exited() || st.ExitStatus() != code {
		p.t.Fatalf("wait status = %v, want exit status %d; stderr: %q", st, code, p.stderr.String())
	}
}

func (p *proc) expectSignaled(sig syscall.Signal) {
	p.t.Helper()
	st := p.wait()
	if !st.Signaled() || st.Signal() != sig {
		p.t.Fatalf("wait status = %v, want terminated by %v; stderr: %q", st, sig, p.stderr.String())
	}
}

func (p *proc) openGate(n int) {
	p.t.Helper()
	if _, err := p.gate.Write(bytes.Repeat([]byte{'.'}, n)); err != nil {
		p.t.Fatal(err)
	}
}

// send sends sig to the process and waits until the receiver reports having
// recorded it, so the reception time is known before the next step.
func (p *proc) sendRecv(sig syscall.Signal, name string) time.Time {
	p.t.Helper()
	p.kill(sig)
	got, at := parseReport(p.t, p.recv.next())
	if got != name {
		p.t.Fatalf("received %q, want %q", got, name)
	}
	return at
}

func waitPidfile(t *testing.T, p *proc, path string) {
	t.Helper()
	until := time.Now().Add(deadline)
	for {
		if data, err := os.ReadFile(path); err == nil {
			if string(data) != strconv.Itoa(p.pid())+"\n" {
				t.Fatalf("pidfile content = %q, want the sigtap pid %d", data, p.pid())
			}
			return
		}
		if !p.running() {
			t.Fatalf("process exited before the pidfile appeared (status %v); stderr: %q", p.status, p.stderr.String())
		}
		if time.Now().After(until) {
			t.Fatalf("pidfile did not appear within %v; stderr: %q", deadline, p.stderr.String())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	until := time.Now().Add(deadline)
	for !cond() {
		if time.Now().After(until) {
			t.Fatalf("%s did not happen within %v", what, deadline)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func pidfilePath(t *testing.T) string { return filepath.Join(t.TempDir(), "sigtap.pid") }

type eventRecord struct {
	Event     string   `json:"event"`
	Timestamp string   `json:"timestamp"`
	PID       *int     `json:"pid,omitempty"`
	Signals   []string `json:"signals,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	Signal    string   `json:"signal,omitempty"`
}

func parseEvent(t *testing.T, line string) eventRecord {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	var ev eventRecord
	if err := dec.Decode(&ev); err != nil {
		t.Fatalf("bad event %q: %v", line, err)
	}
	if _, err := time.Parse(time.RFC3339Nano, ev.Timestamp); err != nil || !strings.HasSuffix(ev.Timestamp, "Z") {
		t.Fatalf("bad event timestamp in %q: %v", line, err)
	}
	return ev
}
