package sigtap

// This file builds the --describe document (docs/SPEC.md §7, interface spec
// C2). The structs fix the key order; nothing is read or opened to build it.

import (
	"bytes"
	"encoding/json"
)

type describeDoc struct {
	SchemaVersion int                `json:"schema_version"`
	Name          string             `json:"name"`
	Version       string             `json:"version"`
	Capabilities  describeCaps       `json:"capabilities"`
	Signals       []string           `json:"signals"`
	Stdout        describeStream     `json:"stdout"`
	EventsFD      describeStream     `json:"events_fd"`
	ExitStatus    describeExitStatus `json:"exit_status"`
}

// describeCaps is empty on platforms where neither capability works.
type describeCaps struct {
	Pidfile  bool                 `json:"pidfile,omitempty"`
	EventsFD *describeEventsFDCap `json:"events_fd,omitempty"`
}

type describeEventsFDCap struct {
	Profile string `json:"profile"`
}

type describeStream struct {
	Format string   `json:"format"`
	Events []string `json:"events"`
}

type describeExitStatus struct {
	Zero string `json:"0"`
	One  string `json:"1"`
	Two  string `json:"2"`
}

// describeJSON returns the --describe output, one JSON line. pidfile and
// eventsFD say whether --pidfile and --events-fd work on this platform; only
// the capabilities that work are listed.
func describeJSON(version string, pidfile, eventsFD bool) []byte {
	doc := describeDoc{
		SchemaVersion: 1,
		Name:          "sigtap",
		Version:       version,
		Signals:       []string{nameUSR1, nameUSR2},
		Stdout:        describeStream{Format: "jsonl", Events: []string{"signal"}},
		EventsFD:      describeStream{Format: "jsonl", Events: []string{"ready", "shutdown"}},
		ExitStatus: describeExitStatus{
			Zero: "broken pipe on stdout, or a metadata option",
			One:  "stdout write error other than broken pipe",
			Two:  "invalid arguments or startup failure",
		},
	}
	doc.Capabilities.Pidfile = pidfile
	if eventsFD {
		doc.Capabilities.EventsFD = &describeEventsFDCap{Profile: "best-effort"}
	}
	return encodeLine(doc)
}

// encodeLine encodes v as one JSON line. The records are plain structs, so
// encoding cannot fail.
func encodeLine(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic("sigtap: encode: " + err.Error())
	}
	return buf.Bytes()
}
