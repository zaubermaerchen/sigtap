// Package sigtap implements the sigtap command: it turns the Unix signals the
// process receives into JSONL records on standard output (docs/SPEC.md).
package sigtap

// This file holds the entry point, the exit codes and the --help text. Process
// behavior lives in run_unix.go; everything here is platform independent.

import (
	"fmt"
	"io"
)

// Exit codes (docs/SPEC.md §8). Termination by a signal has no code: the
// process re-raises the signal instead (interface spec C4.1).
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const usageText = `Usage:
  sigtap [--pidfile PATH] [--events-fd N] SIGNAL...
  sigtap -h | --help
  sigtap --version
  sigtap --describe

sigtap writes each received signal to standard output as one JSON line:

  {"event":"signal","timestamp":"2026-12-09T01:23:45.678901234Z","signal":"USR1"}

SIGNAL is one of USR1, SIGUSR1, USR2 or SIGUSR2 (upper case only). At least
one is required and each may be given once. Arguments after "--" are SIGNALs.

Signals may be merged: the number of lines is not the number of signals sent.
While standard output is blocked, one notification per signal is kept and a
newer one replaces it. The timestamp is the time sigtap received the signal.

Options:
  --pidfile PATH   Create a PID file once sigtap is ready to receive signals,
                   and remove it on exit. An existing path is an error. The
                   directory must be writable only by the current user. Use
                   --pidfile=PATH for a PATH that could be read as an option,
                   for example --pidfile=-h.
  --events-fd N    Write "ready" and "shutdown" events as JSON lines to the
                   inherited descriptor N (N >= 3; a FIFO or socket that is
                   writable and O_NONBLOCK). Events are best-effort: after a
                   failed write they stop and one warning is printed. Not
                   supported on OpenBSD or AIX.
  -h, --help       Print this help and exit.
  --version        Print the version and exit.
  --describe       Print a JSON description of this tool and exit.

Exit status:
  0  standard output was closed by the reader, or a metadata option
  1  standard output write error other than a closed pipe
  2  invalid arguments or startup failure
  After SIGTERM, SIGINT or SIGHUP, sigtap cleans up and then terminates by
  that same signal.
`

// Main runs sigtap with the given arguments (without the program name) and
// returns the exit code. It returns only for exits that are not a termination
// by signal; stdout is the primary output and stderr carries diagnostics.
func Main(args []string, stdout, stderr io.Writer) int {
	opts, err := parseArgs(args)
	if err != nil {
		usageError(stderr, err)
		return exitUsage
	}
	switch opts.mode {
	case modeHelp:
		_, _ = io.WriteString(stdout, usageText)
		return exitOK
	case modeVersion:
		_, _ = fmt.Fprintf(stdout, "sigtap %s\n", currentVersion())
		return exitOK
	case modeDescribe:
		_, _ = stdout.Write(describeJSON(currentVersion(), platformSupported, eventsFDSupported))
		return exitOK
	}
	return run(opts, stdout, stderr)
}

// usageError reports a startup failure that is the caller's mistake.
func usageError(stderr io.Writer, err error) {
	_, _ = fmt.Fprintf(stderr, "sigtap: %v\nTry 'sigtap --help' for more information.\n", err)
}
