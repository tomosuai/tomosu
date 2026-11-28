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
// prints them (flag.ErrHelp); one without prints its usage line.
func runHelp(args []string, out, errw io.Writer) error {
	words := commandWords(args)
	err := runCommand(append(append([]string{}, words...), "-h"), out, errw)
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	var ue usageError
	if errors.As(err, &ue) && strings.HasPrefix(ue.msg, "usage:") {
		fmt.Fprintln(out, ue.msg)
		return nil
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
		u := usageLine{text: line}
		for _, w := range strings.Fields(cmd) {
			if !usageWord.MatchString(w) {
				break
			}
			u.words = append(u.words, strings.Split(w, "|"))
		}
		if len(u.words) > 0 {
			out = append(out, u)
		}
	}
	return out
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
