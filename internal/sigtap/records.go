package sigtap

// This file defines the JSONL records: the primary output record and the
// --events-fd events (docs/SPEC.md §4.1, §6). Field order is part of the
// format as documented, so these are structs and not maps.

import "time"

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

type signalRecord struct {
	Event     string `json:"event"`
	Timestamp string `json:"timestamp"`
	Signal    string `json:"signal"`
}

func newSignalRecord(n notification) []byte {
	return encodeLine(signalRecord{Event: "signal", Timestamp: formatTime(n.at), Signal: n.name})
}

type readyRecord struct {
	Event     string   `json:"event"`
	Timestamp string   `json:"timestamp"`
	PID       int      `json:"pid"`
	Signals   []string `json:"signals"`
}

func newReadyRecord(t time.Time, pid int, signals []string) []byte {
	return encodeLine(readyRecord{Event: "ready", Timestamp: formatTime(t), PID: pid, Signals: signals})
}

type shutdownRecord struct {
	Event     string `json:"event"`
	Timestamp string `json:"timestamp"`
	Reason    string `json:"reason"`
	Signal    string `json:"signal,omitempty"`
}

// Shutdown reasons (docs/SPEC.md §6).
const (
	reasonSignal     = "signal"
	reasonBrokenPipe = "broken-pipe"
	reasonIOError    = "io-error"
)

func newShutdownRecord(t time.Time, reason, signal string) []byte {
	return encodeLine(shutdownRecord{Event: "shutdown", Timestamp: formatTime(t), Reason: reason, Signal: signal})
}
