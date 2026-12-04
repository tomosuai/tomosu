// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// helpAsked reports whether args ask for help: -h, -help or --help before
// any "--".
func helpAsked(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-h", "-help", "--help":
			return true
		}
	}
	return false
}

// runHelp answers `<command> ... -h` and `--help` for every command, and
// exits 0. The command runs with only its command words and -h, so nothing
// it would do with the other arguments happens. A command with flags
// prints them (flag.ErrHelp); one without prints its usage line. An unknown
// command is the same usage error with -h as without it.
func runHelp(args []string, out, errw io.Writer) error {
	words := commandWords(args)
	// A command that needs a subcommand is not run with only -h: its
	// subcommands are listed, and a word none of them is, is unknown.
	if len(words) == 1 && needsSubcommand(usageLines(), words[0]) {
		h := commandHelp(words)
		if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			return usageError{fmt.Sprintf("unknown %s command %q\n\n%s", words[0], args[1], h)}
		}
		fmt.Fprint(out, h)
		return nil
	}
	err := runCommand(append(append([]string{}, words...), "-h"), out, errw)
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	var ue usageError
	if errors.As(err, &ue) && strings.HasPrefix(ue.msg, "usage:") {
		fmt.Fprintln(out, ue.msg)
		return nil
	}
	if errors.As(err, &ue) && strings.HasPrefix(ue.msg, "unknown ") {
		return err
	}
	if h := commandHelp(words); h != "" {
		fmt.Fprint(out, h)
		return nil
	}
	fmt.Fprint(out, usage())
	return nil
}

var usageWord = regexp.MustCompile(`^[a-z][a-z0-9-]*(\|[a-z][a-z0-9-]*)*$`)

// usageLine is a line of usage() and its command words, every word a set
// of alternatives ("fix accept|reject" is fix, then accept or reject).
type usageLine struct {
	text  string
	words [][]string
}

func usageLines() []usageLine {
	var out []usageLine
	prefix := "  " + brand.BinaryName + " "
	for _, line := range strings.Split(usage(), "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		cmd := strings.TrimPrefix(line, prefix)
		if i := strings.Index(cmd, "  "); i >= 0 {
			cmd = cmd[:i] // the description
		}
		// "cloud off | cloud on" and "signals show | export" are two
		// commands on one line.
		var first string
		for i, form := range strings.Split(cmd, " | ") {
			fields := strings.Fields(form)
			if i == 0 && len(fields) > 0 {
				first = fields[0]
			} else if len(fields) > 0 && fields[0] != first {
				fields = append([]string{first}, fields...)
			}
			u := usageLine{text: line}
			for _, w := range fields {
				if !usageWord.MatchString(w) {
					break
				}
				u.words = append(u.words, strings.Split(w, "|"))
			}
			if len(u.words) > 0 && (i == 0 || len(u.words) > 1) {
				out = append(out, u)
			}
		}
	}
	return out
}

// needsSubcommand reports whether every usage line of the command word
// goes on with a subcommand ("cloud status", "cloud off"), so the word
// alone, or with a word no line names, is not a command.
func needsSubcommand(lines []usageLine, word string) bool {
	found := false
	for _, u := range lines {
		if u.names([]string{word}) {
			found = true
			if len(u.words) < 2 {
				return false
			}
		}
	}
	return found
}

// names reports whether the line's command words begin with words.
func (u usageLine) names(words []string) bool {
	if len(words) > len(u.words) {
		return false
	}
	for i, w := range words {
		ok := false
		for _, alt := range u.words[i] {
			ok = ok || alt == w
		}
		if !ok {
			return false
		}
	}
	return true
}

// commandWords is the command part of args ("rules validate" of
// `rules validate -h`, "fix accept" of `fix accept f-1 --help`): the
// longest run of leading words that a usage line names, and at least the
// first.
func commandWords(args []string) []string {
	lines := usageLines()
	named := func(words []string) bool {
		for _, u := range lines {
			if u.names(words) {
				return true
			}
		}
		return false
	}
	n := 1
	for n < len(args) && !strings.HasPrefix(args[n], "-") && named(args[:n+1]) {
		n++
	}
	return args[:n]
}

// commandHelp is the usage lines for the command words.
func commandHelp(words []string) string {
	var b strings.Builder
	for _, u := range usageLines() {
		if u.names(words) {
			b.WriteString(u.text + "\n")
		}
	}
	return b.String()
}
