// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"regexp"
	"strings"
)

// Exit-path analysis: whether a resource acquired in a function is released
// on every way out of it. The language indexers record, per function site,
//
//	exits:   [{line, kind}]   return, raise/throw, panic, or ? propagation
//	finally: [[start, end]]   line ranges of finally blocks
//
// and, per call site, `assigned_to` (the variable the result is stored in)
// and `deferred` (Go: the call runs at function exit). AnnotateExitPaths
// then adds a `resource` fact to every acquiring call.
//
// It is line-based within one function, which is deliberately simple: a
// release is "on all paths" only when it is structurally guaranteed (with /
// using / defer / finally / Rust drop), or when no exit and — in languages
// with exceptions — no other call stands between acquisition and release.

var (
	acquireAssigned   = regexp.MustCompile(`^(open|urlopen|connect|create_connection|socket|Session|ClientSession|getConnection|createConnection|createPool|createReadStream|createWriteStream|Open|OpenFile|Create|CreateTemp|Dial|DialContext|DialTimeout|DialTCP|Listen|ListenTCP|Begin|BeginTx|Query|QueryContext|Queryx|QueryxContext|Get|Post|Do|Head|NewRequest|acquire|getconn|get_connection|checkout|begin|transaction|cursor|NamedTemporaryFile|TemporaryFile|connect_async|open_connection)$`)
	acquireOnReceiver = regexp.MustCompile(`^(acquire|Lock|RLock|lock|lock_shared|try_lock|TryLock)$`)
	releaseName       = regexp.MustCompile(`^(close|Close|aclose|release|Release|unlock|Unlock|RUnlock|unlock_shared|disconnect|end|destroy|quit|shutdown|Shutdown|commit|Commit|rollback|Rollback|dispose|terminate|abort|cleanup|Stop|stop)$`)
	// releaseWithArg names calls that give a handle back by argument:
	// pool.putconn(conn), pool.release(conn).
	releaseWithArg = regexp.MustCompile(`^(putconn|put_connection|return_connection|releaseConnection|release|Release|checkin|close)$`)
)

// acquireContext narrows generic names to the libraries that make them an
// acquisition: os.Open, net.Dial, http.Get, sql BeginTx.
func acquireContext(name string, facts map[string]any) bool {
	ctx := strings.ToLower(str(facts["callee"]) + " " + str(facts["receiver_type"]))
	switch name {
	case "Open", "OpenFile", "Create", "CreateTemp":
		return strings.Contains(ctx, "os.") || strings.Contains(ctx, "os/")
	case "Dial", "DialContext", "DialTimeout", "DialTCP", "Listen", "ListenTCP":
		return strings.Contains(ctx, "net")
	case "Get", "Post", "Head", "Do", "NewRequest":
		return strings.Contains(ctx, "http")
	case "Begin", "BeginTx", "Query", "QueryContext", "Queryx", "QueryxContext":
		// A rows cursor holds its connection until it is closed.
		return strings.Contains(ctx, "sql") || strings.Contains(ctx, "db") || strings.Contains(ctx, "pgx")
	}
	return true
}

// AnnotateExitPaths adds the `resource` fact to acquiring call sites.
// exceptions says whether any call can leave the function (Python,
// JavaScript); raii says resources are released when they go out of scope
// (Rust).
func AnnotateExitPaths(f *File, exceptions, raii bool) {
	type fnInfo struct {
		site    *Site
		exits   []map[string]any
		finally [][2]int
	}
	var fns []fnInfo
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind != SiteFunction {
			continue
		}
		fi := fnInfo{site: s}
		if ex, ok := s.Facts["exits"].([]any); ok {
			for _, e := range ex {
				if m, ok := e.(map[string]any); ok {
					fi.exits = append(fi.exits, m)
				}
			}
		}
		if fr, ok := s.Facts["finally"].([]any); ok {
			for _, r := range fr {
				if p, ok := r.([]any); ok && len(p) == 2 {
					a, _ := p[0].(int64)
					b, _ := p[1].(int64)
					fi.finally = append(fi.finally, [2]int{int(a), int(b)})
				}
			}
		}
		fns = append(fns, fi)
	}
	enclosing := func(line int) *fnInfo {
		var best *fnInfo
		for i := range fns {
			fn := &fns[i]
			if line >= fn.site.Line && line <= fn.site.EndLine && (best == nil || fn.site.Line >= best.site.Line) {
				best = fn
			}
		}
		return best
	}
	// Call sites, indexed for the scan below.
	var calls []*Site
	for i := range f.Sites {
		if f.Sites[i].Kind == SiteCall {
			calls = append(calls, &f.Sites[i])
		}
	}
	for _, s := range calls {
		name := str(s.Facts["name"])
		handle := str(s.Facts["assigned_to"])
		cm := s.Facts["context_manager"]
		managed := cm == true || (cm != nil && cm != false && cm != "")
		switch {
		case managed && acquireAssigned.MatchString(name) && acquireContext(name, s.Facts):
			handle = "with"
		case handle != "" && acquireAssigned.MatchString(name) && acquireContext(name, s.Facts):
		case handle == "" && acquireOnReceiver.MatchString(name):
			// mu.Lock(), lock.acquire(): the receiver is the handle. A
			// stored result (lock = threading.Lock()) is construction.
			handle = str(s.Facts["receiver"])
		default:
			handle = ""
		}
		if handle == "" {
			continue
		}
		fn := enclosing(s.Line)
		res := map[string]any{"handle": handle, "released": false, "release_via": "none",
			"released_on_all_paths": false, "exits_before_release": int64(0), "calls_between": int64(0),
			"release_lines": []any{}, "release_names": []any{}}
		if managed {
			res["released"], res["release_via"], res["released_on_all_paths"] = true, "with", true
			s.Facts["resource"] = res
			continue
		}
		if raii {
			res["released"], res["release_via"], res["released_on_all_paths"] = true, "drop", true
			s.Facts["resource"] = res
			continue
		}
		if fn == nil {
			s.Facts["resource"] = res
			continue
		}
		var releases []*Site
		for _, c := range calls {
			if c == s || c.Line < fn.site.Line || c.Line > fn.site.EndLine {
				continue
			}
			recv := str(c.Facts["receiver"])
			onHandle := releaseName.MatchString(str(c.Facts["name"])) && (recv == handle || strings.HasPrefix(recv, handle+"."))
			byArg := false
			if releaseWithArg.MatchString(str(c.Facts["name"])) {
				if args, ok := c.Facts["args"].([]any); ok {
					for _, a := range args {
						if a == handle {
							byArg = true
						}
					}
				}
			}
			if !onHandle && !byArg {
				continue
			}
			if c.Line < s.Line && c.Facts["deferred"] != true {
				continue
			}
			releases = append(releases, c)
		}
		if len(releases) == 0 {
			s.Facts["resource"] = res
			continue
		}
		lines, names := []any{}, []any{}
		via := "explicit"
		first := releases[0].Line
		for _, r := range releases {
			lines = append(lines, int64(r.Line))
			// release_names: which calls count as the release (close, commit,
			// Unlock...), so a rule can tell closing a connection from
			// committing on it.
			names = append(names, str(r.Facts["name"]))
			if r.Line < first {
				first = r.Line
			}
			if r.Facts["deferred"] == true {
				via = "defer"
			}
			for _, fr := range fn.finally {
				if r.Line >= fr[0] && r.Line <= fr[1] && fr[1] >= s.Line && via != "defer" {
					via = "finally"
				}
			}
		}
		res["released"], res["release_lines"], res["release_names"], res["release_via"] = true, lines, names, via
		if via == "defer" || via == "finally" {
			res["released_on_all_paths"] = true
			s.Facts["resource"] = res
			continue
		}
		// In Go, `if err != nil { return }` right after the acquisition runs
		// only when nothing was acquired; its exits do not leak.
		var guard *Site
		if !exceptions {
			for i := range f.Sites {
				g := &f.Sites[i]
				// The guard follows the call's last line: a query whose SQL
				// spans several lines ends well after it starts.
				end := s.EndLine
				if end < s.Line {
					end = s.Line
				}
				if g.Kind == SiteExcept && g.Line >= s.Line && g.Line <= end+1 {
					guard = g
				}
			}
		}
		exits := int64(0)
		for _, e := range fn.exits {
			l, _ := e["line"].(int64)
			if guard != nil && int(l) >= guard.Line && int(l) <= guard.EndLine {
				continue
			}
			if int(l) > s.Line && int(l) < first {
				exits++
			}
		}
		between := int64(0)
		for _, c := range calls {
			if c.Line > s.Line && c.Line < first && c.Line >= fn.site.Line && c.Line <= fn.site.EndLine {
				between++
			}
		}
		res["exits_before_release"], res["calls_between"] = exits, between
		res["released_on_all_paths"] = exits == 0 && (!exceptions || between == 0)
		s.Facts["resource"] = res
	}
}

// ExitFacts is a helper for language indexers: it builds the exits and
// finally facts of a function site.
type ExitFacts struct {
	Exits   []any
	Finally []any
}

// Exit records a way out of the function.
func (e *ExitFacts) Exit(line int, kind string) {
	e.Exits = append(e.Exits, map[string]any{"line": int64(line), "kind": kind})
}

// FinallyBlock records the lines of a finally block.
func (e *ExitFacts) FinallyBlock(start, end int) {
	e.Finally = append(e.Finally, []any{int64(start), int64(end)})
}
