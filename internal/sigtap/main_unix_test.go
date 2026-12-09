//go:build unix

package sigtap

// This file lets the test binary act as the sigtap executable: when
// SIGTAP_TEST_MAIN=1 is set, TestMain installs the test-only hooks described by
// other SIGTAP_TEST_* variables and runs Main with the process arguments. These
// variables are read only here, never by production code.

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	envMain   = "SIGTAP_TEST_MAIN"
	envClock  = "SIGTAP_TEST_CLOCK"       // "step": every clock read advances one second
	envGate   = "SIGTAP_TEST_GATE_FIFO"   // writer reads one byte from this FIFO at the gate point
	envPoint  = "SIGTAP_TEST_GATE_POINT"  // "pending" (before taking), "inflight" (after taking) or "finish" (in finish, after termination began)
	envRecv   = "SIGTAP_TEST_RECV_FIFO"   // receiver reports "NAME TIMESTAMP" after each reception
	envTake   = "SIGTAP_TEST_TAKE_FIFO"   // writer reports "NAME TIMESTAMP" after taking a notification
	envInject = "SIGTAP_TEST_INJECT_USR1" // "1": send USR1 to self between receiver start and pidfile creation
	envReport = "SIGTAP_TEST_REPORT_FIFO" // reports "publish-returned" after the pidfile publish step returned
	envTerm   = "SIGTAP_TEST_TERM_SELF"   // "startup", "pidfile-failure", "pidfile-create-failure", "hold-finish" or "hold-ending": send SIGTERM to self at that point
)

func TestMain(m *testing.M) {
	if os.Getenv(envMain) == "1" {
		os.Exit(childMain())
	}
	os.Exit(m.Run())
}

// publishBlockedOnLock reports whether some goroutine is inside the PID file
// publish step, waiting for the lifecycle lock. It reads goroutine stacks
// because the lock exposes no waiter state.
func publishBlockedOnLock() bool {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "(*pidLifecycle).publish") && strings.Contains(g, "sync.(*Mutex).lockSlow") {
			return true
		}
	}
	return false
}

func openFIFO(path string) *os.File {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "test child:", err)
		os.Exit(70)
	}
	return f
}

func childMain() int {
	if os.Getenv(envClock) == "step" {
		var n atomic.Int64
		start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		now = func() time.Time { return start.Add(time.Duration(n.Add(1)) * time.Second) }
	}

	waitGate := func() {}
	if path := os.Getenv(envGate); path != "" {
		gate := openFIFO(path)
		waitGate = func() {
			var b [1]byte
			if _, err := gate.Read(b[:]); err != nil {
				os.Exit(70)
			}
		}
	}

	var recv, take *os.File
	if path := os.Getenv(envRecv); path != "" {
		recv = openFIFO(path)
	}
	if path := os.Getenv(envTake); path != "" {
		take = openFIFO(path)
	}

	var report *os.File
	if path := os.Getenv(envReport); path != "" {
		report = openFIFO(path)
	}

	injected := make(chan struct{}, 16)
	hookReceived = func(name string, at time.Time) {
		if recv != nil {
			fmt.Fprintf(recv, "%s %s\n", name, at.UTC().Format(time.RFC3339Nano))
		}
		select {
		case injected <- struct{}{}:
		default:
		}
	}

	inflight := os.Getenv(envPoint) == "inflight"
	if os.Getenv(envPoint) == "pending" {
		hookBeforeTake = waitGate
	}
	hookAfterTake = func(n notification) {
		if take != nil {
			fmt.Fprintf(take, "%s %s\n", n.name, n.at.UTC().Format(time.RFC3339Nano))
		}
		if inflight {
			waitGate()
		}
	}

	if os.Getenv(envInject) == "1" {
		hookStartup = func() {
			if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
				fmt.Fprintln(os.Stderr, "test child:", err)
				os.Exit(70)
			}
			select {
			case <-injected:
			case <-time.After(10 * time.Second):
				fmt.Fprintln(os.Stderr, "test child: injected signal was not received")
				os.Exit(70)
			}
		}
	}

	// The termination watcher reports through hookTerminated once it has
	// processed the signal, so the hook can wait for that without sleeping.
	if point := os.Getenv(envTerm); point != "" {
		handled := make(chan struct{}, 1)
		hookTerminated = func() {
			select {
			case handled <- struct{}{}:
			default:
			}
		}
		termSelf := func() {
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				fmt.Fprintln(os.Stderr, "test child:", err)
				os.Exit(70)
			}
			select {
			case <-handled:
			case <-time.After(10 * time.Second):
				fmt.Fprintln(os.Stderr, "test child: injected SIGTERM was not handled")
				os.Exit(70)
			}
		}
		switch point {
		case "startup":
			hookStartup = termSelf
		case "hold-finish":
			// The exit path is held (at the gate) right where it begins, and
			// startup carries on meanwhile. The PID file publish step runs in
			// that window and reports back before the exit path is released.
			began := make(chan struct{}, 1)
			hookFinishBegan = func() {
				began <- struct{}{}
				waitGate()
			}
			hookStartup = func() {
				if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
					fmt.Fprintln(os.Stderr, "test child:", err)
					os.Exit(70)
				}
				select {
				case <-began:
				case <-time.After(10 * time.Second):
					fmt.Fprintln(os.Stderr, "test child: termination did not begin")
					os.Exit(70)
				}
			}
			if report != nil {
				hookPublishReturned = func() { fmt.Fprintln(report, "publish-returned") }
			}
		case "hold-ending":
			// The exit path is held right after it recorded that termination
			// began (inside the lifecycle's critical section once it is one),
			// and startup carries on meanwhile. The hold waits until the
			// publish step either returned (it got through the window) or is
			// blocked on the lifecycle lock, reports which, and only then
			// waits for the gate. No sleeps: it polls observable state.
			began := make(chan struct{}, 1)
			var returned atomic.Bool
			hookPublishEntered = func() {
				if report != nil {
					fmt.Fprintln(report, "publish-entered")
				}
			}
			hookPublishReturned = func() {
				returned.Store(true)
				if report != nil {
					fmt.Fprintln(report, "publish-returned")
				}
			}
			hookTerminationBegan = func() {
				began <- struct{}{}
				deadline := time.Now().Add(10 * time.Second)
				for !returned.Load() && !publishBlockedOnLock() {
					if time.Now().After(deadline) {
						fmt.Fprintln(os.Stderr, "test child: publish neither returned nor blocked")
						os.Exit(70)
					}
					runtime.Gosched()
				}
				if report != nil && !returned.Load() {
					fmt.Fprintln(report, "publish-blocked")
				}
				waitGate()
			}
			hookStartup = func() {
				if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
					fmt.Fprintln(os.Stderr, "test child:", err)
					os.Exit(70)
				}
				select {
				case <-began:
				case <-time.After(10 * time.Second):
					fmt.Fprintln(os.Stderr, "test child: termination did not begin")
					os.Exit(70)
				}
			}
		case "pidfile-failure":
			hookPidfileFailed = termSelf
		case "pidfile-create-failure":
			hookPidfileCreateFailed = termSelf
		}
	}

	return Main(os.Args[1:], os.Stdout, os.Stderr)
}
