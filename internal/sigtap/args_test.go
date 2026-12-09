package sigtap

// This file tests command-line parsing (docs/SPEC.md §3): valid forms, the
// precedence of --help, and every invalid form that must end in exit status 2.

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseArgsValid(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want options
	}{
		{"USR1", []string{"USR1"}, options{signals: []string{"USR1"}}},
		{"SIGUSR1", []string{"SIGUSR1"}, options{signals: []string{"USR1"}}},
		{"USR2", []string{"USR2"}, options{signals: []string{"USR2"}}},
		{"SIGUSR2", []string{"SIGUSR2"}, options{signals: []string{"USR2"}}},
		{"both", []string{"USR1", "USR2"}, options{signals: []string{"USR1", "USR2"}}},
		{"both keeps command-line order", []string{"SIGUSR2", "USR1"}, options{signals: []string{"USR2", "USR1"}}},
		{"pidfile separate", []string{"--pidfile", "p.pid", "USR1"}, options{pidfile: "p.pid", pidfileSet: true, signals: []string{"USR1"}}},
		{"pidfile equals", []string{"--pidfile=p.pid", "USR1"}, options{pidfile: "p.pid", pidfileSet: true, signals: []string{"USR1"}}},
		{"pidfile value starting with dash", []string{"--pidfile", "-p", "USR1"}, options{pidfile: "-p", pidfileSet: true, signals: []string{"USR1"}}},
		{"events-fd separate", []string{"--events-fd", "3", "USR1"}, options{eventsFD: 3, eventsFDSet: true, signals: []string{"USR1"}}},
		{"events-fd equals", []string{"--events-fd=10", "USR1"}, options{eventsFD: 10, eventsFDSet: true, signals: []string{"USR1"}}},
		{"events-fd largest C int", []string{"--events-fd", "2147483647", "USR1"}, options{eventsFD: 2147483647, eventsFDSet: true, signals: []string{"USR1"}}},
		{"interleaved", []string{"USR1", "--pidfile", "p", "USR2", "--events-fd=4"}, options{pidfile: "p", pidfileSet: true, eventsFD: 4, eventsFDSet: true, signals: []string{"USR1", "USR2"}}},
		{"double dash then signals", []string{"--", "USR1"}, options{signals: []string{"USR1"}}},
		{"options then double dash", []string{"--pidfile", "p", "--", "USR2", "SIGUSR1"}, options{pidfile: "p", pidfileSet: true, signals: []string{"USR2", "USR1"}}},
		{"help short", []string{"-h"}, options{mode: modeHelp}},
		{"help long", []string{"--help"}, options{mode: modeHelp}},
		{"help wins over valid args", []string{"--pidfile", "p", "USR1", "--help"}, options{mode: modeHelp}},
		{"help wins over errors", []string{"--bogus", "-h", "usr1"}, options{mode: modeHelp}},
		{"help wins over version", []string{"--version", "--help"}, options{mode: modeHelp}},
		{"help wins over a missing value", []string{"--pidfile", "--help"}, options{mode: modeHelp}},
		{"help as the value of pidfile", []string{"--pidfile", "-h", "USR1"}, options{mode: modeHelp}},
		{"help after a double dash taken as pidfile value", []string{"--pidfile", "--", "-h"}, options{mode: modeHelp}},
		{"help after a double dash taken as events-fd value", []string{"--events-fd", "--", "--help"}, options{mode: modeHelp}},
		{"double dash as pidfile value is not a terminator", []string{"--pidfile", "--", "USR1"}, options{pidfile: "--", pidfileSet: true, signals: []string{"USR1"}}},
		{"version", []string{"--version"}, options{mode: modeVersion}},
		{"describe", []string{"--describe"}, options{mode: modeDescribe}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(tt.args)
			if err != nil {
				t.Fatalf("parseArgs(%q) error: %v", tt.args, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseArgs(%q) = %+v, want %+v", tt.args, got, tt.want)
			}
		})
	}
}

func TestParseArgsInvalid(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string // substring of the error message
	}{
		{"no arguments", nil, "at least one SIGNAL"},
		{"options only", []string{"--pidfile", "p"}, "at least one SIGNAL"},
		{"unknown name", []string{"USR3"}, "USR3"},
		{"lowercase", []string{"usr1"}, "usr1"},
		{"mixed case prefix", []string{"SigUSR1"}, "SigUSR1"},
		{"number", []string{"10"}, "10"},
		{"other signal", []string{"TERM"}, "TERM"},
		{"duplicate", []string{"USR1", "USR1"}, "more than once"},
		{"duplicate via SIG prefix", []string{"USR1", "SIGUSR1"}, "more than once"},
		{"duplicate via SIG prefix reversed", []string{"SIGUSR2", "USR2"}, "more than once"},
		{"empty signal", []string{""}, "unknown signal"},
		{"pidfile empty separate", []string{"--pidfile", "", "USR1"}, "non-empty"},
		{"pidfile empty equals", []string{"--pidfile=", "USR1"}, "non-empty"},
		{"pidfile missing value", []string{"USR1", "--pidfile"}, "requires a value"},
		{"pidfile twice", []string{"--pidfile", "a", "--pidfile", "b", "USR1"}, "more than once"},
		{"pidfile twice mixed forms", []string{"--pidfile", "a", "--pidfile=b", "USR1"}, "more than once"},
		{"events-fd twice", []string{"--events-fd", "3", "--events-fd=4", "USR1"}, "more than once"},
		{"events-fd missing value", []string{"USR1", "--events-fd"}, "requires a value"},
		{"events-fd 0", []string{"--events-fd", "0", "USR1"}, ">= 3"},
		{"events-fd 2", []string{"--events-fd", "2", "USR1"}, ">= 3"},
		{"events-fd negative", []string{"--events-fd", "-1", "USR1"}, "decimal"},
		{"events-fd plus sign", []string{"--events-fd", "+3", "USR1"}, "decimal"},
		{"events-fd non-numeric", []string{"--events-fd=abc", "USR1"}, "decimal"},
		{"events-fd empty", []string{"--events-fd=", "USR1"}, "decimal"},
		{"events-fd float", []string{"--events-fd", "3.0", "USR1"}, "decimal"},
		{"events-fd hex", []string{"--events-fd", "0x3", "USR1"}, "decimal"},
		{"events-fd overflow", []string{"--events-fd", "99999999999999999999", "USR1"}, "out of range"},
		{"events-fd just above C int", []string{"--events-fd", "2147483648", "USR1"}, "out of range"},
		{"events-fd low 32 bits alias fd 3", []string{"--events-fd", "4294967299", "USR1"}, "out of range"},
		{"unknown long option", []string{"--bogus", "USR1"}, "unknown option"},
		{"unknown short option", []string{"-x", "USR1"}, "unknown option"},
		{"single dash", []string{"-", "USR1"}, "unknown option"},
		{"unknown option after signals", []string{"USR1", "--bogus"}, "unknown option"},
		{"version with signal", []string{"--version", "USR1"}, "only argument"},
		{"signal then version", []string{"USR1", "--version"}, "only argument"},
		{"version with pidfile", []string{"--version", "--pidfile", "p"}, "only argument"},
		{"describe with signal", []string{"--describe", "USR1"}, "only argument"},
		{"describe with pidfile", []string{"--pidfile", "p", "--describe"}, "only argument"},
		{"version and describe", []string{"--version", "--describe"}, "only argument"},
		{"version twice", []string{"--version", "--version"}, "only argument"},
		{"version with value", []string{"--version=1"}, "unknown option"},
		{"help with value", []string{"--help=1", "USR1"}, "unknown option"},
		{"help after double dash is a signal", []string{"--", "--help"}, "unknown signal"},
		{"short help after double dash is a signal", []string{"USR1", "--", "-h"}, "unknown signal"},
		{"double dash after a pidfile that is itself a value terminates", []string{"--pidfile", "--pidfile", "--", "-h"}, "unknown signal"},
		{"options after double dash are signals", []string{"--", "--pidfile", "p"}, "unknown signal"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(tt.args)
			if err == nil {
				t.Fatalf("parseArgs(%q) = %+v, want an error containing %q", tt.args, got, tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseArgs(%q) error = %q, want it to contain %q", tt.args, err, tt.want)
			}
		})
	}
}
