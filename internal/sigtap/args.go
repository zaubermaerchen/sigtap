package sigtap

// This file parses the command line (docs/SPEC.md §3). It is hand-written so
// the rules (help priority, "--", "--opt=value", exactly-once options) do not
// depend on the quirks of package flag. It has no side effects.

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type mode int

const (
	modeRun mode = iota
	modeHelp
	modeVersion
	modeDescribe
)

// Signal names as they appear in records and events.
const (
	nameUSR1 = "USR1"
	nameUSR2 = "USR2"
)

type options struct {
	mode        mode
	pidfile     string
	pidfileSet  bool // kept apart from the value so "--pidfile ''" is not "unset"
	eventsFD    int
	eventsFDSet bool
	signals     []string // canonical names, in command-line order
}

// parseArgs returns the options for args, or a usage error.
func parseArgs(args []string) (options, error) {
	// -h and --help win over every other argument, including errors
	// (interface spec C1). Arguments after "--" are SIGNALs, not options. The
	// word after a bare --pidfile or --events-fd is that option's value, so a
	// "--" there does not end the options, which keeps this scan consistent
	// with the main loop below; "-h" there still prints help.
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if a == "-h" || a == "--help" {
			return options{mode: modeHelp}, nil
		}
		if (a == "--pidfile" || a == "--events-fd") && i+1 < len(args) {
			if v := args[i+1]; v == "-h" || v == "--help" {
				return options{mode: modeHelp}, nil
			}
			i++
		}
	}

	var o options
	seen := map[string]bool{}
	addSignal := func(arg string) error {
		var name string
		switch arg {
		case "USR1", "SIGUSR1":
			name = nameUSR1
		case "USR2", "SIGUSR2":
			name = nameUSR2
		default:
			return fmt.Errorf("unknown signal %q (supported: USR1, USR2)", arg)
		}
		if seen[name] {
			return fmt.Errorf("signal %s specified more than once", name)
		}
		seen[name] = true
		o.signals = append(o.signals, name)
		return nil
	}

	signalsOnly := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if signalsOnly {
			if err := addSignal(a); err != nil {
				return options{}, err
			}
			continue
		}
		switch {
		case a == "--":
			signalsOnly = true
		case a == "--version" || a == "--describe":
			if len(args) != 1 {
				return options{}, fmt.Errorf("%s must be the only argument", a)
			}
			if a == "--version" {
				return options{mode: modeVersion}, nil
			}
			return options{mode: modeDescribe}, nil
		case a == "--pidfile" || strings.HasPrefix(a, "--pidfile="):
			value, next, err := optionValue(args, i, "--pidfile")
			if err != nil {
				return options{}, err
			}
			i = next
			if o.pidfileSet {
				return options{}, errors.New("--pidfile specified more than once")
			}
			if value == "" {
				return options{}, errors.New("--pidfile requires a non-empty path")
			}
			o.pidfile, o.pidfileSet = value, true
		case a == "--events-fd" || strings.HasPrefix(a, "--events-fd="):
			value, next, err := optionValue(args, i, "--events-fd")
			if err != nil {
				return options{}, err
			}
			i = next
			if o.eventsFDSet {
				return options{}, errors.New("--events-fd specified more than once")
			}
			fd, err := parseFD(value)
			if err != nil {
				return options{}, err
			}
			o.eventsFD, o.eventsFDSet = fd, true
		case strings.HasPrefix(a, "-"):
			return options{}, fmt.Errorf("unknown option %q", a)
		default:
			if err := addSignal(a); err != nil {
				return options{}, err
			}
		}
	}
	if len(o.signals) == 0 {
		return options{}, errors.New("at least one SIGNAL is required (USR1 or USR2)")
	}
	return o, nil
}

// optionValue returns the value of the option at args[i], given either as
// "--name=value" or as the following argument, and the index of the last
// argument it consumed. A following argument is taken verbatim even if it
// starts with "-".
func optionValue(args []string, i int, name string) (value string, last int, err error) {
	if v, ok := strings.CutPrefix(args[i], name+"="); ok {
		return v, i, nil
	}
	if i+1 >= len(args) {
		return "", i, fmt.Errorf("option %s requires a value", name)
	}
	return args[i+1], i + 1, nil
}

func parseFD(s string) (int, error) {
	notDecimal := fmt.Errorf("--events-fd must be a decimal integer, got %q", s)
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, notDecimal
	}
	n, convErr := strconv.ParseInt(s, 10, 64)
	if errors.Is(convErr, strconv.ErrRange) {
		n = math.MaxInt64 // all digits, too large: report it as out of range below
	} else if convErr != nil {
		return 0, notDecimal
	}
	if n < 3 {
		return 0, fmt.Errorf("--events-fd must be a decimal integer >= 3, got %q", s)
	}
	// The value reaches system calls as a C int. Some kernels use only its low
	// 32 bits, so a larger value could silently name another descriptor.
	if n > math.MaxInt32 {
		return 0, fmt.Errorf("--events-fd %q is out of range (N <= %d)", s, math.MaxInt32)
	}
	return int(n), nil
}
