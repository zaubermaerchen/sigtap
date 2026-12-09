//go:build unix

package sigtap

// This file holds in-process tests of runner internals that cannot be made
// deterministic from outside: the writer's handling of an ended run and the
// refusal to subscribe to an empty signal list.

import (
	"bytes"
	"testing"
	"time"
)

type notifyWriter struct{ wrote chan struct{} }

func (w notifyWriter) Write(p []byte) (int, error) {
	select {
	case w.wrote <- struct{}{}:
	default:
	}
	return len(p), nil
}

func TestWriterDropsTakenNotificationOnceEnding(t *testing.T) {
	w := notifyWriter{wrote: make(chan struct{}, 1)}
	r := &runner{stdout: w, mb: newMailbox()}
	r.mb.Put(nameUSR1, time.Unix(1, 0))
	r.ending.Store(true)

	returned := make(chan struct{})
	go func() {
		r.write()
		close(returned)
	}()
	select {
	case <-w.wrote:
		t.Fatal("the writer wrote a notification after termination began")
	case <-returned:
	case <-time.After(deadline):
		t.Fatal("the writer neither dropped the notification nor returned")
	}
	if n := r.mb.outstanding(); n != 0 {
		t.Fatalf("outstanding = %d, want the dropped notification released", n)
	}
}

func TestRunRefusesToSubscribeToNoSignals(t *testing.T) {
	// signal.Notify with an empty list would subscribe to every signal.
	var stdout, stderr bytes.Buffer
	result := make(chan int, 1)
	go func() { result <- run(options{}, &stdout, &stderr) }()
	select {
	case code := <-result:
		if code != exitUsage || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("run = %d, stdout %q, stderr %q; want 2, empty, a diagnostic", code, &stdout, &stderr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not refuse an empty signal list")
	}
}
