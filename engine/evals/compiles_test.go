// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package evals

import (
	"os/exec"
	"testing"
)

// The node check must accept CommonJS and ES modules in a .js file on every
// Node version (older ones check .js as CommonJS only), and still catch a
// real syntax error.
func TestCompilesJavaScript(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH")
	}
	for _, tc := range []struct {
		name, src string
		ok        bool
	}{
		{"commonjs", "const http = require('http');\nmodule.exports = { get: (u) => http.get(u) };\n", true},
		{"module", "import http from 'http';\nexport const get = (u) => http.get(u);\n", true},
		{"module with top-level await", "import fs from 'fs/promises';\nexport const data = await fs.readFile('x');\n", true},
		{"syntax error", "const x = ;\n", false},
		{"module syntax error", "import http from 'http';\nexport const get = (u) => { http.get(u);\n", false},
	} {
		msg := compiles("example.js", []byte(tc.src))
		if tc.ok && msg != "" {
			t.Errorf("%s: want it to compile, got %q", tc.name, msg)
		}
		if !tc.ok && msg == "" {
			t.Errorf("%s: want a syntax error, got none", tc.name)
		}
	}
	if msg := compiles("example.mjs", []byte("export const a = 1;\n")); msg != "" {
		t.Errorf(".mjs module: got %q", msg)
	}
	if msg := compiles("example.cjs", []byte("export const a = 1;\n")); msg == "" {
		t.Error(".cjs with export: want an error, got none")
	}
}
