// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// -h and --help on every command in the usage text print usage and are not
// an error (main exits 0 for flag.ErrHelp), and the command does nothing
// else: no request reaches the engine.
func TestHelpOnEveryCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(brand.Env("DATA_DIR"), home+"/data")
	t.Setenv(brand.Env("SIGNALS_ON_EXIT"), "0")
	t.Setenv(brand.Env("LLM_ENABLED"), "false")
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "no", http.StatusTeapot)
	}))
	defer srv.Close()
	t.Setenv(brand.Env("ENGINE"), srv.URL)

	var cmds [][]string
	seen := map[string]bool{}
	for _, u := range usageLines() {
		cmds = append(cmds, expand(u.words)...)
		for _, w := range u.words[0] {
			if !seen[w] { // the command word alone too: "cloud -h"
				seen[w] = true
				cmds = append(cmds, []string{w})
			}
		}
	}
	if len(cmds) < 50 {
		t.Fatalf("found only %d commands in the usage text", len(cmds))
	}
	for _, words := range cmds {
		for _, h := range []string{"-h", "--help"} {
			args := append(append([]string{}, words...), h)
			type result struct {
				err    error
				outLen int
				text   string
			}
			done := make(chan result, 1)
			go func() {
				var r result
				r.text = withStderr(t, func(out, errw io.Writer) {
					var b bytes.Buffer
					r.err = run(args, io.MultiWriter(out, &b), errw)
					r.outLen = b.Len()
				})
				done <- r
			}()
			select {
			case r := <-done:
				if r.err != nil && !errors.Is(r.err, flag.ErrHelp) {
					t.Errorf("%s: %v", strings.Join(args, " "), r.err)
				}
				if r.err == nil && r.outLen == 0 {
					t.Errorf("%s: printed nothing", strings.Join(args, " "))
				}
				// A backticked word in a flag's usage becomes its
				// placeholder ("-github login github"): only types may show.
				for _, m := range flagPlaceholder.FindAllStringSubmatch(r.text, -1) {
					if !flagTypes[m[1]] {
						t.Errorf("%s: flag line %q shows %q as its value (a backtick in the usage string)", strings.Join(args, " "), m[0], m[1])
					}
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("%s: still running", strings.Join(args, " "))
			}
		}
	}
	if n := requests.Load(); n > 0 {
		t.Errorf("help sent %d request(s) to the engine", n)
	}
	var wrote []string
	filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			wrote = append(wrote, p)
		}
		return nil
	})
	if len(wrote) > 0 {
		t.Errorf("help wrote %v", wrote)
	}
}

var (
	flagPlaceholder = regexp.MustCompile(`(?m)^  -[a-z0-9-]+ (\S+)`)
	flagTypes       = map[string]bool{"string": true, "int": true, "int64": true, "uint": true, "uint64": true,
		"float": true, "duration": true, "value": true}
)

// -h on a two-word command prints that command's own usage, not the whole
// list of commands, and an unknown command is an error with -h as without.
func TestHelpIsTheCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(brand.Env("DATA_DIR"), home+"/data")
	t.Setenv(brand.Env("ENGINE"), "http://127.0.0.1:1")
	global := strings.SplitN(usage(), "\n", 2)[0]
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"rules", "validate", "-h"}, []string{"rules validate [paths...]"}},
		{[]string{"cloud", "status", "-h"}, []string{"cloud status", "-json"}},
		{[]string{"cloud", "off", "--help"}, []string{"cloud off", "-data-dir"}},
		{[]string{"settings", "get", "-h"}, []string{"settings get", "-engine"}},
		{[]string{"integrations", "test", "-h"}, []string{"usage: integrations test github|gitlab|bitbucket"}},
		{[]string{"integrations", "test", "github", "-h"}, []string{"integrations test", "-token"}},
		{[]string{"fix", "accept", "-h"}, []string{"fix accept", "-dry-run", "-pr"}},
		{[]string{"config", "init", "-h"}, []string{"config init", "-env", "-out"}},
		{[]string{"keys", "generate", "-h"}, []string{"keys generate", "-out", "-force"}},
		{[]string{"login", "github", "-h"}, []string{"login github", "-device"}},
		{[]string{"connect", "github", "-h"}, []string{"connect github", "-org"}},
		{[]string{"memory", "reset", "-h"}, []string{"memory reset", "-yes"}},
		{[]string{"scan", "-h"}, []string{"-github string", "-index string"}},
	} {
		var err error
		got := withStderr(t, func(out, errw io.Writer) { err = run(tc.args, out, errw) })
		name := strings.Join(tc.args, " ")
		if err != nil && !errors.Is(err, flag.ErrHelp) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Contains(got, global) {
			t.Errorf("%s: printed the whole usage", name)
		}
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in\n%s", name, w, got)
			}
		}
	}
	for _, args := range [][]string{{"doctor", "-h"}, {"doctor", "--help"}, {"rules", "nope", "-h"}} {
		var out, errw bytes.Buffer
		err := run(args, &out, &errw)
		var ue usageError
		if !errors.As(err, &ue) || !strings.HasPrefix(ue.msg, "unknown ") {
			t.Errorf("%s: want an unknown-command error, got %v", strings.Join(args, " "), err)
		}
		if code, _ := exitFor(err); code == 0 {
			t.Errorf("%s: exit 0", strings.Join(args, " "))
		}
	}
}

// withStderr runs f and returns what it wrote to out, errw and the
// process's stderr, where a flag set prints its flags.
func withStderr(t *testing.T, f func(out, errw io.Writer)) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	var piped bytes.Buffer
	done := make(chan struct{})
	go func() { io.Copy(&piped, r); close(done) }()
	var out, errw bytes.Buffer
	func() {
		defer func() { os.Stderr = saved; w.Close() }()
		f(&out, &errw)
	}()
	<-done
	return out.String() + errw.String() + piped.String()
}

// Help after a positional argument still asks for help, and does not run
// the command with that argument.
func TestHelpAfterArguments(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"rules", "new", "my-rule", "--dir", dir, "-h"},
		{"rules", "validate", dir + "/missing", "--help"},
		{"scan", dir, "--help"},
	} {
		var out, errw bytes.Buffer
		if err := run(args, &out, &errw); err != nil && !errors.Is(err, flag.ErrHelp) {
			t.Errorf("%s: %v", strings.Join(args, " "), err)
		}
	}
	if m, _ := filepath.Glob(dir + "/*"); len(m) > 0 {
		t.Errorf("help created %v", m)
	}
	// After "--" it is an argument, not a request for help.
	if helpAsked([]string{"--", "-h"}) {
		t.Error("-h after -- is an argument")
	}
}

// main exits 0 for help, however a command wraps it.
func TestHelpExitsZero(t *testing.T) {
	for _, err := range []error{flag.ErrHelp, fmt.Errorf("scan: %w", flag.ErrHelp)} {
		if code, msg := exitFor(err); code != 0 || msg != "" {
			t.Errorf("%v: exit %d, %q", err, code, msg)
		}
	}
	if code, _ := exitFor(errors.New("boom")); code != 1 {
		t.Errorf("an error exits 1, got %d", code)
	}
	if code, _ := exitFor(usageError{"usage: x"}); code != 2 {
		t.Errorf("a usage error exits 2, got %d", code)
	}
}

func expand(words [][]string) [][]string {
	out := [][]string{{}}
	for _, alts := range words {
		var next [][]string
		for _, prefix := range out {
			for _, a := range alts {
				next = append(next, append(append([]string{}, prefix...), a))
			}
		}
		out = next
	}
	return out
}

func TestVersionLine(t *testing.T) {
	v, c := brand.Version, brand.Commit
	defer func() { brand.Version, brand.Commit = v, c }()
	for _, tc := range []struct{ version, commit, want string }{
		{"4c385c1", "4c385c1", brand.BinaryName + " 4c385c1"},
		{"4c385c1-dirty", "4c385c1", brand.BinaryName + " 4c385c1-dirty"},
		{"v0.1.0", "4c385c1", brand.BinaryName + " v0.1.0 (4c385c1)"},
		{"v0.1.0-3-g4c385c1", "4c385c1", brand.BinaryName + " v0.1.0-3-g4c385c1 (4c385c1)"},
		{"dev", "unknown", brand.BinaryName + " dev (unknown)"},
	} {
		brand.Version, brand.Commit = tc.version, tc.commit
		if got := versionLine(); got != tc.want {
			t.Errorf("version %q commit %q: got %q, want %q", tc.version, tc.commit, got, tc.want)
		}
	}
}
