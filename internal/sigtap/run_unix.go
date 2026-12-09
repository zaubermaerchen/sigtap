//go:build unix

package sigtap

// This file runs sigtap on Unix: startup in the order of docs/SPEC.md §5.1,
// the receiver and writer goroutines of §4.2, and the exit paths of §5.2.
//
// Goroutines:
//   - receiver: reads the data signals and records them in the mailbox. It
//     never waits for the writer.
//   - writer: takes notifications from the mailbox and writes them to standard
//     output. It may block there.
//   - termination watcher: waits for SIGTERM, SIGINT or SIGHUP and cleans up
//     without waiting for the writer (interface spec C4.3).
//   - the main goroutine only waits for the outcome and then exits, so a
//     blocked write can never hold up an exit.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Test-only injection points (docs/SPEC.md §9). They are overridden from _test.go
// files only and are not part of any interface.
var (
	// now is the clock for reception times and event timestamps.
	now = time.Now
	// hookStartup runs after the receiver starts and before the PID file is
	// created, so a test can make a signal arrive during startup.
	hookStartup func()
	// hookReceived runs in the receiver after a notification is recorded.
	hookReceived func(name string, at time.Time)
	// hookBeforeTake runs in the writer before it waits for a notification.
	hookBeforeTake func()
	// hookAfterTake runs in the writer after it took a notification and before
	// it writes it, so a test can hold a notification in flight.
	hookAfterTake func(n notification)
	// hookPidfileCreateFailed runs right after PID file creation failed and
	// before the failure path claims the exit, so a test can let a termination
	// signal claim it first.
	hookPidfileCreateFailed func()
	// hookPidfileFailed runs after PID file creation failed and before the
	// diagnostics are flushed, so a test can deliver a signal in that window.
	hookPidfileFailed func()
	// hookPublishReturned runs after the PID file publish step returned
	// (created, refused because termination began, or failed), so a test can
	// observe the file system at that point.
	hookPublishReturned func()
	// hookTerminationBegan runs in the exit path right after it recorded that
	// termination began, so a test can hold the exit path in that window. It
	// runs inside the lifecycle's critical section, so a concurrent PID file
	// publish waits for it.
	hookTerminationBegan func()
	// hookPublishEntered runs when the PID file publish step starts, before
	// it takes the lifecycle lock.
	hookPublishEntered func()
	// hookFinishBegan runs at the start of the exit path, once it is decided
	// that termination began and before the shutdown event is written, so a
	// test can hold the exit path there while startup carries on.
	hookFinishBegan func()
	// hookTerminated runs in the termination watcher after it handled a
	// termination signal, whether or not that signal decided the exit, so a
	// test can wait for observable evidence that the signal was processed.
	hookTerminated func()
)

const (
	// reraiseGrace is how long to wait for the re-raised signal to end the
	// process before falling back to exit(128+n) (interface spec C4.1, 2).
	reraiseGrace = 100 * time.Millisecond
)

var dataSignals = map[string]syscall.Signal{
	nameUSR1: syscall.SIGUSR1,
	nameUSR2: syscall.SIGUSR2,
}

var termNames = map[syscall.Signal]string{
	syscall.SIGTERM: "TERM",
	syscall.SIGINT:  "INT",
	syscall.SIGHUP:  "HUP",
}

// outcome is how the process ends: by re-raising sig, or with exit code code.
type outcome struct {
	sig  syscall.Signal
	code int
}

type runner struct {
	stdout io.Writer
	stderr io.Writer
	opts   options

	mb     *mailbox
	lc     pidLifecycle
	events *eventSink // nil without --events-fd

	// finished makes the first exit cause win; ending lets startup see that a
	// termination has already begun.
	finished sync.Once
	ending   atomic.Bool
	exitCh   chan outcome

	diagMu   sync.Mutex
	diagDone []chan struct{}
}

func run(opts options, stdout, stderr io.Writer) int {
	r := &runner{stdout: stdout, stderr: stderr, opts: opts, mb: newMailbox(), exitCh: make(chan outcome, 1)}

	// signal.Notify with an empty list subscribes to every signal (G2), so
	// refuse before any side effect. parseArgs already requires a SIGNAL.
	if len(opts.signals) == 0 {
		usageError(stderr, errors.New("no SIGNAL to subscribe to"))
		return exitUsage
	}

	// 1. Validation, before any side effect (C3). The PID file path is made
	// absolute now so later chdir calls cannot move it (O1, G6).
	if opts.eventsFDSet && !eventsFDSupported {
		usageError(stderr, errors.New("--events-fd is not supported on this platform"))
		return exitUsage
	}
	if opts.pidfileSet {
		abs, err := filepath.Abs(opts.pidfile)
		if err != nil {
			usageError(stderr, fmt.Errorf("--pidfile: %v", err))
			return exitUsage
		}
		opts.pidfile = abs
	}
	if opts.eventsFDSet {
		sink, err := openEventsFD(opts.eventsFD, r.diag)
		if err != nil {
			usageError(stderr, err)
			return exitUsage
		}
		r.events = sink
		defer sink.close()
	}

	// 2. Termination signals first, so one arriving during startup still
	// cleans up (G6). SIGINT and SIGHUP stay ignored if they were ignored at
	// startup (C4.1). Notify is never called with an empty list, which would
	// subscribe to every signal; SIGTERM keeps the list non-empty.
	termSignals := []os.Signal{syscall.SIGTERM}
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGHUP} {
		if !signal.Ignored(s) {
			termSignals = append(termSignals, s)
		}
	}
	termCh := make(chan os.Signal, 1)
	signal.Notify(termCh, termSignals...)
	go r.watchTermination(termCh)

	// 3-4. Subscribe the requested signals and start receiving.
	var subscribed []os.Signal
	for _, name := range opts.signals {
		subscribed = append(subscribed, dataSignals[name])
	}
	dataCh := make(chan os.Signal, 16)
	signal.Notify(dataCh, subscribed...)
	go r.receive(dataCh)

	if hookStartup != nil {
		hookStartup()
	}

	// 5. PID file. On failure nothing has been written to stdout because the
	// writer has not started; the pending notification is simply dropped.
	if opts.pidfileSet {
		if hookPublishEntered != nil {
			hookPublishEntered()
		}
		ok, err := r.lc.publish(opts.pidfile)
		if hookPublishReturned != nil {
			hookPublishReturned()
		}
		if err != nil {
			if hookPidfileCreateFailed != nil {
				hookPidfileCreateFailed()
			}
			// Claim the exit: a termination signal arriving after this point
			// while the diagnostic is flushed must not emit a shutdown event
			// or change the exit status 2 (nothing was started, so nothing to
			// clean up). If the termination watcher claimed it first, the
			// signal decides the exit and is re-raised (C4.1), not status 2.
			claimed := false
			r.finished.Do(func() { r.ending.Store(true); claimed = true })
			if !claimed {
				// Report the failure anyway; on the signal path it may be lost
				// (docs/SPEC.md §5.2).
				r.diag(fmt.Sprintf("cannot create pidfile: %v", err))
				return r.wait()
			}
			r.diag(fmt.Sprintf("cannot create pidfile: %v", err))
			if hookPidfileFailed != nil {
				hookPidfileFailed()
			}
			r.flushDiag()
			return exitUsage
		}
		if !ok {
			// Termination began first; it finishes the exit.
			return r.wait()
		}
	}

	// 6-7. Start writing, then announce readiness. A termination that began
	// meanwhile owns the exit, so neither is started.
	if r.ending.Load() {
		return r.wait()
	}
	go r.write()
	if r.events != nil {
		r.events.emit(newReadyRecord(now(), os.Getpid(), opts.signals))
	}
	return r.wait()
}

// receive records each data signal with the time it was read from the channel.
func (r *runner) receive(ch <-chan os.Signal) {
	for s := range ch {
		at := now()
		name := nameUSR1
		if s == syscall.SIGUSR2 {
			name = nameUSR2
		}
		r.mb.Put(name, at)
		if hookReceived != nil {
			hookReceived(name, at)
		}
	}
}

// write takes notifications from the mailbox and writes them to stdout. A
// write error ends the process through finish.
func (r *runner) write() {
	for {
		if hookBeforeTake != nil {
			hookBeforeTake()
		}
		n, _ := r.mb.next(nil)
		if hookAfterTake != nil {
			hookAfterTake(n)
		}
		// Notifications still pending when termination began are discarded
		// (docs/SPEC.md §5.2); the check is only best-effort against the
		// exit that is already under way.
		if r.ending.Load() {
			r.mb.done()
			return
		}
		_, err := r.stdout.Write(newSignalRecord(n))
		r.mb.done()
		if err == nil {
			continue
		}
		if errors.Is(err, syscall.EPIPE) {
			r.finish(outcome{code: exitOK}, reasonBrokenPipe, "", "")
		} else {
			r.finish(outcome{code: exitError}, reasonIOError, "", fmt.Sprintf("write to standard output: %v", err))
		}
		return
	}
}

// watchTermination handles the first termination signal.
func (r *runner) watchTermination(ch <-chan os.Signal) {
	s := (<-ch).(syscall.Signal)
	r.finish(outcome{sig: s}, reasonSignal, termNames[s], "")
	if hookTerminated != nil {
		hookTerminated()
	}
}

// finish runs the single exit path: it marks the PID file lifecycle as
// terminating, then writes the shutdown event, then PID file removal,
// then the outcome for the main goroutine. Whichever cause comes first wins;
// a later one (for example a broken pipe after SIGTERM) does nothing. Nothing
// here waits for the writer or for output.
func (r *runner) finish(o outcome, reason, sigName, diagMsg string) {
	r.finished.Do(func() {
		// Before anything else, so a PID file cannot be published while the
		// shutdown event is written; end below removes one that already exists.
		// ending is recorded inside the lifecycle's critical section so that
		// "termination began" and "publication forbidden" change together:
		// nobody can observe a published PID file after ending became true.
		r.lc.stop(func() {
			r.ending.Store(true)
			if hookTerminationBegan != nil {
				hookTerminationBegan()
			}
		})
		if hookFinishBegan != nil {
			hookFinishBegan()
		}
		if diagMsg != "" {
			r.diag(diagMsg)
		}
		if r.events != nil {
			r.events.emitLast(newShutdownRecord(now(), reason, sigName))
		}
		if err := r.lc.end(); err != nil {
			r.diag(fmt.Sprintf("pidfile: %v", err))
		}
		r.exitCh <- o
	})
}

// wait returns the exit code once an exit cause has finished its cleanup; for
// a termination signal it re-raises the signal and does not return normally.
func (r *runner) wait() int {
	o := <-r.exitCh
	if o.sig != 0 {
		reraise(o.sig)
		return 128 + int(o.sig)
	}
	r.flushDiag()
	return o.code
}

// reraise ends the process with sig itself, so the parent sees a termination
// by that signal (interface spec C4.1). exit(128+n) is the last resort when
// the signal did not end the process.
func reraise(sig syscall.Signal) {
	signal.Reset(sig)
	_ = syscall.Kill(os.Getpid(), sig)
	time.Sleep(reraiseGrace)
	os.Exit(128 + int(sig))
}

// diag writes a diagnostic line to stderr from its own goroutine, so a blocked
// stderr cannot stop reception, output or termination (interface spec C6).
func (r *runner) diag(msg string) {
	done := make(chan struct{})
	r.diagMu.Lock()
	r.diagDone = append(r.diagDone, done)
	r.diagMu.Unlock()
	go func() {
		defer close(done)
		_, _ = io.WriteString(r.stderr, "sigtap: "+msg+"\n")
	}()
}

// flushDiag gives pending diagnostics a bounded chance to be written before a
// normal exit. It is not used on the termination-signal path.
func (r *runner) flushDiag() {
	r.diagMu.Lock()
	pending := append([]chan struct{}(nil), r.diagDone...)
	r.diagMu.Unlock()
	timeout := time.After(diagFlushTimeout)
	for _, done := range pending {
		select {
		case <-done:
		case <-timeout:
			return
		}
	}
}
