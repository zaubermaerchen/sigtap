package sigtap

// This file tests that a startup diagnostic never keeps Main from returning,
// whatever kind of writer stderr is (interface spec C3, G3).

import (
	"bufio"
	"io"
	"testing"
	"time"
)

// failureDeadline is only the point at which a hang is declared a failure; it
// does not order anything.
const failureDeadline = 5 * time.Second

func mainReturns(t *testing.T, args []string, stderr io.Writer) int {
	t.Helper()
	got := make(chan int, 1)
	go func() { got <- Main(args, io.Discard, stderr) }()
	select {
	case code := <-got:
		return code
	case <-time.After(failureDeadline):
		t.Fatal("Main did not return: the diagnostic write blocked the exit")
		return -1
	}
}

func TestUsageErrorWithUnreadPipeStderrExits2(t *testing.T) {
	pr, pw := io.Pipe()
	// Closing unblocks the abandoned writer goroutine.
	t.Cleanup(func() { _ = pr.Close(); _ = pw.Close() })
	if code := mainReturns(t, []string{"--bogus"}, pw); code != exitUsage {
		t.Errorf("Main = %d, want %d", code, exitUsage)
	}
}

func TestUsageErrorWithBufferedPipeStderrExits2(t *testing.T) {
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pr.Close(); _ = pw.Close() })
	// A bufio.Writer over a blocked pipe flushes only when its buffer fills.
	bw := bufio.NewWriterSize(pw, 1)
	if code := mainReturns(t, []string{"--bogus"}, bw); code != exitUsage {
		t.Errorf("Main = %d, want %d", code, exitUsage)
	}
}
