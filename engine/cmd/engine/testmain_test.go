// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// TestMain keeps tests off the network and out of this computer's own
// settings:
//
//   - a scan's learning-signals upload on exit (sendOnExit) is turned off
//     unless a test turns it back on;
//   - HOME (USERPROFILE on Windows) is a temporary folder for the whole run,
//     so the default data folder, the user account's data folder (where
//     `cloud off` writes) and the CLI sessions file are temporary too, and no
//     test reads or changes this computer's own switch;
//   - the cloud notices are dropped unless a test captures them.
//
// After the run it fails if anything new appeared in the real home's
// configuration folder (~/.tomosu), so a test that writes there is caught.
func TestMain(m *testing.M) {
	os.Setenv(brand.Env("SIGNALS_ON_EXIT"), "0")
	os.Unsetenv("DO_NOT_TRACK")
	realDir := ""
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		realDir = filepath.Join(h, strings.TrimPrefix(strings.TrimPrefix(brand.ConfigDir, "~"), "/"))
	}
	before := treeOf(realDir)
	home, err := os.MkdirTemp("", "engine-test-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	noticeOut = io.Discard
	code := m.Run()
	if leaked := newIn(before, treeOf(realDir)); len(leaked) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: tests wrote into the real home's %s (they must use the temporary HOME):\n  %s\n", realDir, strings.Join(leaked, "\n  "))
		code = 1
	}
	os.RemoveAll(home)
	os.Exit(code)
}

// treeOf lists every path under dir ("" or missing: none).
func treeOf(dir string) map[string]bool {
	out := map[string]bool{}
	if dir == "" {
		return out
	}
	_ = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err == nil {
			out[p] = true
		}
		return nil
	})
	return out
}

// newIn is the paths in after that were not in before, leaving out the
// files SQLite keeps beside an open database (an engine of this computer's
// own may be running from the real home while the tests run).
func newIn(before, after map[string]bool) []string {
	var out []string
	for p := range after {
		if before[p] || strings.HasSuffix(p, "-wal") || strings.HasSuffix(p, "-shm") || strings.HasSuffix(p, "-journal") {
			continue
		}
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
