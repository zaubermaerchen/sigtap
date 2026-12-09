package sigtap

// This file tests the --describe document (docs/SPEC.md §7) and the --help
// and --version output produced through Main.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const describeUnix = `{"schema_version":1,"name":"sigtap","version":"v9.9.9","capabilities":{"pidfile":true,"events_fd":{"profile":"best-effort"}},"signals":["USR1","USR2"],"stdout":{"format":"jsonl","events":["signal"]},"events_fd":{"format":"jsonl","events":["ready","shutdown"]},"exit_status":{"0":"broken pipe on stdout, or a metadata option","1":"stdout write error other than broken pipe","2":"invalid arguments or startup failure"}}` + "\n"

const describeOther = `{"schema_version":1,"name":"sigtap","version":"v9.9.9","capabilities":{},"signals":["USR1","USR2"],"stdout":{"format":"jsonl","events":["signal"]},"events_fd":{"format":"jsonl","events":["ready","shutdown"]},"exit_status":{"0":"broken pipe on stdout, or a metadata option","1":"stdout write error other than broken pipe","2":"invalid arguments or startup failure"}}` + "\n"

func TestDescribeJSON(t *testing.T) {
	if got := string(describeJSON("v9.9.9", true, true)); got != describeUnix {
		t.Errorf("supported platform:\n got %s\nwant %s", got, describeUnix)
	}
	if got := string(describeJSON("v9.9.9", false, false)); got != describeOther {
		t.Errorf("unsupported platform:\n got %s\nwant %s", got, describeOther)
	}
}

func TestDescribeListsOnlyWorkingCapabilities(t *testing.T) {
	var doc struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(describeJSON("v1", true, false), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Capabilities["pidfile"] != true {
		t.Errorf("capabilities = %v, want pidfile", doc.Capabilities)
	}
	if _, ok := doc.Capabilities["events_fd"]; ok {
		t.Errorf("capabilities = %v, must not list events_fd", doc.Capabilities)
	}
}

func TestDescribeFollowsPlatformConstants(t *testing.T) {
	code, out, _ := runMain("--describe")
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	var doc struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc.Capabilities["pidfile"] == true; got != platformSupported {
		t.Errorf("pidfile capability = %v, platformSupported = %v", got, platformSupported)
	}
	if _, got := doc.Capabilities["events_fd"]; got != eventsFDSupported {
		t.Errorf("events_fd capability = %v, eventsFDSupported = %v", got, eventsFDSupported)
	}
}

func TestHelpShowsDashPrefixedPidfileForm(t *testing.T) {
	_, out, _ := runMain("--help")
	if !strings.Contains(out, "--pidfile=-h") {
		t.Errorf("help does not show the --pidfile=-h form:\n%s", out)
	}
	if !strings.Contains(out, "OpenBSD or AIX") {
		t.Errorf("help does not note that --events-fd is unsupported on OpenBSD or AIX:\n%s", out)
	}
}

func TestDescribeHasCommonFields(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal(describeJSON("v1", true, true), &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema_version", "name", "version", "capabilities"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("missing %q", key)
		}
	}
	if _, ok := doc["interface_version"]; ok {
		t.Error("interface_version must not be emitted until the interface spec v1 is final")
	}
}

func runMain(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = Main(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestMainDescribe(t *testing.T) {
	code, out, errOut := runMain("--describe")
	if code != 0 || errOut != "" {
		t.Fatalf("code = %d, stderr = %q", code, errOut)
	}
	var doc struct {
		Name         string         `json:"name"`
		Version      string         `json:"version"`
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output is not JSON: %v: %q", err, out)
	}
	if doc.Name != "sigtap" || doc.Version == "" {
		t.Errorf("doc = %+v", doc)
	}
	if !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 {
		t.Errorf("output must be exactly one line: %q", out)
	}
	if platformSupported && doc.Capabilities["pidfile"] != true {
		t.Errorf("capabilities = %v, want pidfile", doc.Capabilities)
	}
	if !platformSupported && len(doc.Capabilities) != 0 {
		t.Errorf("capabilities = %v, want empty", doc.Capabilities)
	}
}

func TestMainVersion(t *testing.T) {
	old := version
	version = "v1.2.3"
	t.Cleanup(func() { version = old })
	code, out, errOut := runMain("--version")
	if code != 0 || out != "sigtap v1.2.3\n" || errOut != "" {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, out, errOut)
	}
}

func TestMainHelpDoesNotCreatePidfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.pid")
	code, out, errOut := runMain("--pidfile", path, "USR1", "--help")
	if code != 0 || errOut != "" || !strings.Contains(out, "Usage:") {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, out, errOut)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("pidfile was created: %v", err)
	}
}

func TestMainUsageErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.pid")
	for _, args := range [][]string{
		{"--describe", "USR1"},
		{"--version", "--describe"},
		{"--pidfile", path},
		{"--pidfile", path, "usr1"},
		{"--events-fd", "2", "USR1"},
	} {
		code, out, errOut := runMain(args...)
		if code != 2 || out != "" {
			t.Errorf("%q: code = %d, stdout = %q, want 2 and empty stdout", args, code, out)
		}
		if !strings.HasPrefix(errOut, "sigtap: ") || !strings.Contains(errOut, "--help") {
			t.Errorf("%q: stderr = %q, want a sigtap diagnostic with a hint", args, errOut)
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%q: pidfile was created: %v", args, err)
		}
	}
}
