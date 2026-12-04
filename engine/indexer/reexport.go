// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"sort"
	"strings"
)

// Re-exported imports (Python). A repository often wraps a third-party
// package in a module of its own and imports it from there:
//
//	pkg/_compat.py:   try: import httpx2 as httpx
//	                  except ImportError: import httpx
//	pkg/client.py:    from ._compat import httpx
//	                  self.session = httpx.Client()
//
// Each file is indexed on its own, so client.py's calls come out as
// `_compat.httpx.Client.request`, hidden from every check keyed on
// `^httpx\.`. Once every file is indexed, resolvePyReexports follows such a
// name through the repository's own modules to the package it ends at and
// rewrites the resolved names (callees, receiver types, call lists) to
// start there: `httpx.Client.request`. Only names that end outside the
// repository are rewritten; one module re-exporting another of the
// repository's modules is left as written. When a module binds a name both
// to an alias and to the package of that name (the try/except above), the
// package of the same name wins.

// maxReexportHops bounds the chain of modules a name is followed through.
const maxReexportHops = 4

// textFacts hold source text, not resolved names, and are never rewritten.
var textFacts = map[string]bool{
	"receiver": true, "args": true, "kwarg": true, "arg_values": true, "kwarg_values": true,
	"arg_vars": true, "kwarg_vars": true, "strings": true, "fn_strings": true, "names": true,
	"fn_names": true, "first_string": true, "text": true, "comments": true, "statements": true,
	"pattern": true, "path": true, "var": true, "alias": true, "model": true,
}

func resolvePyReexports(idx *Index, modKey map[string]int) {
	if idx == nil {
		return
	}
	has := false
	for fi := range idx.Files {
		if idx.Files[fi].Language == "python" && len(idx.Files[fi].Bindings) > 0 {
			has = true
			break
		}
	}
	if !has {
		return
	}
	// What each module binds at top level, the package of the same name
	// winning over an alias (`import httpx` over `import httpx2 as httpx`).
	exports := map[int]map[string]string{}
	for fi := range idx.Files {
		f := &idx.Files[fi]
		if f.Language != "python" {
			continue
		}
		m := map[string]string{}
		for _, b := range f.Bindings {
			if !b.TopLevel {
				continue
			}
			if cur, ok := m[b.Name]; ok && cur == b.Name && b.Target != b.Name {
				continue
			}
			m[b.Name] = b.Target
		}
		exports[fi] = m
	}
	abs := func(fi int, t string) string {
		if strings.HasPrefix(t, ".") {
			return pyRelative(idx.Files[fi].Path, t)
		}
		return t
	}
	// localSplit finds the longest prefix of a dotted name that is one of the
	// repository's modules.
	localSplit := func(name string) (int, string, bool) {
		for i := len(name); i > 0; i = strings.LastIndex(name[:i], ".") {
			if t, ok := modKey[name[:i]]; ok {
				return t, strings.TrimPrefix(name[i:], "."), true
			}
		}
		return 0, "", false
	}
	// external follows a fully qualified dotted name through the
	// repository's modules and returns the name outside it that it ends at.
	var external func(name string, hops int) (string, bool)
	external = func(name string, hops int) (string, bool) {
		fi, rest, ok := localSplit(name)
		if !ok {
			return name, true
		}
		if rest == "" || hops >= maxReexportHops {
			return "", false
		}
		first, tail := rest, ""
		if i := strings.Index(rest, "."); i >= 0 {
			first, tail = rest[:i], rest[i:]
		}
		t, ok := exports[fi][first]
		if !ok {
			return "", false // defined in the module itself
		}
		if strings.HasPrefix(t, ".") {
			// A relative import always stays in the repository: one that
			// leads to no indexed module is a module the scan skipped.
			if _, _, local := localSplit(abs(fi, t)); !local {
				return "", false
			}
		}
		e, ok := external(abs(fi, t)+tail, hops+1)
		if !ok {
			return "", false
		}
		return e, true
	}

	for fi := range idx.Files {
		f := &idx.Files[fi]
		if f.Language != "python" || len(f.Bindings) == 0 {
			continue
		}
		// Callee prefix -> fully qualified name it stands for.
		prefixes := map[string]string{}
		for _, b := range f.Bindings {
			if b.Prefix == "" {
				continue
			}
			a := abs(fi, b.Target)
			if _, _, local := localSplit(a); !local {
				continue
			}
			prefixes[b.Prefix] = a
		}
		if len(prefixes) == 0 {
			continue
		}
		cache := map[string]string{}
		rewrite := func(s string) string {
			if r, ok := cache[s]; ok {
				return r
			}
			out := s
			for i := len(s); i > 0; i = strings.LastIndex(s[:i], ".") {
				a, ok := prefixes[s[:i]]
				if !ok {
					continue
				}
				// Names ending inside the repository stay as written.
				if e, ok := external(a+s[i:], 0); ok {
					out = e
				}
				break
			}
			cache[s] = out
			return out
		}
		added := map[string]bool{}
		changed := false
		for si := range f.Sites {
			for k, v := range f.Sites[si].Facts {
				if textFacts[k] {
					continue
				}
				if nv, ch := rewriteNames(v, rewrite, added); ch {
					f.Sites[si].Facts[k] = nv
					changed = true
				}
			}
		}
		if !changed {
			continue
		}
		// The packages reached this way count as imported by the file, so a
		// check scoped to them (scope.frameworks, code.imports) applies.
		have := map[string]bool{}
		imports, _ := f.Facts["imports"].([]any)
		for _, im := range imports {
			if s, ok := im.(string); ok {
				have[s] = true
			}
		}
		for _, p := range sortedKeysBool(added) {
			if !have[p] {
				imports = append(imports, p)
				have[p] = true
			}
		}
		if f.Facts != nil {
			f.Facts["imports"] = imports
		}
	}
}

// rewriteNames applies rewrite to every resolved name in a fact value,
// recording the top-level package of each name it changed.
func rewriteNames(v any, rewrite func(string) string, added map[string]bool) (any, bool) {
	switch x := v.(type) {
	case string:
		if !strings.Contains(x, ".") {
			return x, false
		}
		if r := rewrite(x); r != x {
			added[strings.SplitN(r, ".", 2)[0]] = true
			return r, true
		}
	case []any:
		changed := false
		for i, e := range x {
			if ne, ch := rewriteNames(e, rewrite, added); ch {
				x[i] = ne
				changed = true
			}
		}
		return x, changed
	case []string:
		changed := false
		for i, e := range x {
			if ne, ch := rewriteNames(e, rewrite, added); ch {
				x[i] = ne.(string)
				changed = true
			}
		}
		return x, changed
	case map[string]any:
		changed := false
		for k, e := range x {
			if textFacts[k] {
				continue
			}
			if ne, ch := rewriteNames(e, rewrite, added); ch {
				x[k] = ne
				changed = true
			}
		}
		return x, changed
	case []map[string]any:
		changed := false
		for _, m := range x {
			if _, ch := rewriteNames(m, rewrite, added); ch {
				changed = true
			}
		}
		return x, changed
	}
	return v, false
}

func sortedKeysBool(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
