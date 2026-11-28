package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
	for _, u := range usageLines() {
		cmds = append(cmds, expand(u.words)...)
	}
	if len(cmds) < 50 {
		t.Fatalf("found only %d commands in the usage text", len(cmds))
	}
	for _, words := range cmds {
		for _, h := range []string{"-h", "--help"} {
			args := append(append([]string{}, words...), h)
			var out, errw bytes.Buffer
			done := make(chan error, 1)
			go func() { done <- run(args, &out, &errw) }()
			select {
			case err := <-done:
				if err != nil && !errors.Is(err, flag.ErrHelp) {
					t.Errorf("%s: %v", strings.Join(args, " "), err)
				}
				if err == nil && out.Len() == 0 {
					t.Errorf("%s: printed nothing", strings.Join(args, " "))
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("%s: still running", strings.Join(args, " "))
			}
		}
	}
	if n := requests.Load(); n > 0 {
		t.Errorf("help sent %d request(s) to the engine", n)
	}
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
