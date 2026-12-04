// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Project is one package or module found from its dependency manifests: the
// libraries it uses and the runtime it targets. It is recorded once per
// project in the index and merged into the facts of every source file that
// belongs to it (see CodeFacts), so checks can depend on versions.
type Project struct {
	// Path is the project's directory, slash-separated, relative to the
	// repository root ("" for the root).
	Path      string `json:"path"`
	Ecosystem string `json:"ecosystem"` // python, node, go, rust
	// Module is the Go module path from go.mod, so imports of the
	// repository's own packages can be mapped to folders.
	Module    string   `json:"module,omitempty"`
	Manifests []string `json:"manifests"`
	// Runtime is the declared runtime requirement as written, e.g. ">=3.10",
	// "1.22", ">=18".
	Runtime string `json:"runtime,omitempty"`
	// Dependencies maps a library to its locked version when a lockfile
	// exists, else to the declared requirement.
	Dependencies map[string]string `json:"dependencies,omitempty"`
}

// Ecosystem returns the dependency ecosystem of a language.
func Ecosystem(language string) string {
	switch language {
	case "python":
		return "python"
	case "javascript", "typescript":
		return "node"
	case "go":
		return "go"
	case "rust":
		return "rust"
	}
	return ""
}

// ProjectFor returns the nearest project of the file's ecosystem: in the
// file's directory or the closest one above it.
func (ix *Index) ProjectFor(f *File) *Project {
	eco := Ecosystem(f.Language)
	if eco == "" || len(ix.Projects) == 0 {
		return nil
	}
	var best *Project
	for i := range ix.Projects {
		p := &ix.Projects[i]
		if p.Ecosystem != eco || !inDir(f.Path, p.Path) {
			continue
		}
		if best == nil || len(p.Path) > len(best.Path) {
			best = p
		}
	}
	return best
}

func inDir(file, dir string) bool {
	if dir == "" {
		return true
	}
	return strings.HasPrefix(file, dir+"/")
}

var versionNum = regexp.MustCompile(`(\d+)(?:\.(\d+))?`)

// MinVersion returns the major and minor numbers of the lowest version a
// requirement allows: ">=3.10,<4" gives 3, 10; "^18.2" gives 18, 2;
// "1.22.1" gives 1, 22.
func MinVersion(spec string) (major, minor int, ok bool) {
	m := versionNum.FindStringSubmatch(spec)
	if m == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	if m[2] != "" {
		minor, _ = strconv.Atoi(m[2])
	}
	return major, minor, true
}

// ProjectFacts are the file facts CodeFacts adds from a project's manifest.
// They are there only when the repository has one (requirements.txt,
// package.json, go.mod, Cargo.toml…), so a rule must test for them with has().
var ProjectFacts = []string{"project", "runtime", "runtime_major", "runtime_minor", "deps", "browser_app"}

// A browser app is a Node project built for the browser (a UI library and a
// browser bundler) with no server framework. Its files run in a browser tab,
// so server rules (timeouts on outbound calls, graceful shutdown, event-loop
// blocking) do not apply to them. Next, Nuxt, Remix and SvelteKit mix server
// and client code and are classified per file instead.
var (
	browserUI      = []string{"react", "react-dom", "vue", "svelte", "preact", "solid-js", "@angular/core", "lit"}
	browserBundler = []string{"vite", "react-scripts", "@vitejs/plugin-react", "@vitejs/plugin-vue", "webpack", "parcel", "@angular/cli", "@angular-devkit/build-angular", "@sveltejs/vite-plugin-svelte"}
	serverSide     = []string{"next", "nuxt", "@remix-run/node", "@sveltejs/kit", "astro", "express", "fastify", "koa", "@nestjs/core", "hono", "@hapi/hapi"}
)

// BrowserApp reports whether a project's dependencies make it a browser app.
func BrowserApp(p *Project) bool {
	if p == nil || p.Ecosystem != "node" {
		return false
	}
	any := func(names []string) bool {
		for _, n := range names {
			if _, ok := p.Dependencies[n]; ok {
				return true
			}
		}
		return false
	}
	// React Native and Expo apps run on a phone, never as a server.
	if any([]string{"react-native", "expo"}) {
		return true
	}
	return any(browserUI) && any(browserBundler) && !any(serverSide)
}

// CodeFacts returns the file-level facts checks see for f: its own facts
// plus its project's (project, runtime, runtime_major, runtime_minor and
// deps). f.Facts itself is not changed.
func (ix *Index) CodeFacts(f *File) map[string]any {
	p := ix.ProjectFor(f)
	if p == nil {
		return f.Facts
	}
	out := make(map[string]any, len(f.Facts)+6)
	for k, v := range f.Facts {
		out[k] = v
	}
	out["project"] = p.Path
	if p.Path == "" {
		out["project"] = "."
	}
	if p.Runtime != "" {
		out["runtime"] = p.Runtime
		if ma, mi, ok := MinVersion(p.Runtime); ok {
			out["runtime_major"] = ma
			out["runtime_minor"] = mi
		}
	}
	deps := make(map[string]any, len(p.Dependencies))
	for k, v := range p.Dependencies {
		deps[k] = v
	}
	out["deps"] = deps
	if BrowserApp(p) {
		out["browser_app"] = true
		if f.Facts["is_server"] != true {
			out["is_client"] = true
		}
	}
	return out
}

// WithCodeFacts returns a copy of f whose Facts include its project's facts.
func (ix *Index) WithCodeFacts(f *File) *File {
	c := *f
	c.Facts = ix.CodeFacts(f)
	return &c
}

// Dir returns the slash-separated directory of a repository path ("" for
// the root).
func Dir(p string) string {
	d := path.Dir(p)
	if d == "." || d == "/" {
		return ""
	}
	return d
}
