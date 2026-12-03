// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Cross-function analysis. LinkCalls resolves calls to functions defined in
// the same index (same file, same package, or an imported module of the
// repository) and propagates what each function does — its effects — along
// those calls, so a check can see through helpers:
//
//	call site:     target {file, function}, target_effects, target_reaches
//	function site: effects (own), reaches_effects (own and through calls),
//	               callers, calls_local, reachable_from_route
//	any site:      in_route_path (in a route handler or a function one reaches)
//
// Effects are coarse categories: http, db, cache, queue, model, sleep, lock,
// file, subprocess. Resolution is by name and import path; dynamic dispatch
// is not followed, so a missing target means "not known", never "none".

const maxCallDepth = 6

var effectPatterns = []struct {
	effect string
	re     *regexp.Regexp
}{
	{"http", regexp.MustCompile(`(?i)(^|[./])(requests|httpx|aiohttp|urllib3|urllib\.request|http\.client|axios|got|node-fetch|undici|superagent|ky|net/http|reqwest|hyper|ureq|surf)([./:]|$)|^fetch$|^globalThis\.fetch$`)},
	{"db", regexp.MustCompile(`(?i)(sqlalchemy|psycopg|asyncpg|pymysql|mysql|sqlite3|django\.db|\.objects\.|peewee|tortoise|database/sql|sqlx|gorm|pgx|diesel|sea_orm|tokio_postgres|prisma|typeorm|sequelize|knex|mongoose|mongodb|pymongo|motor|(^|[./])pg([./]|$))`)},
	{"cache", regexp.MustCompile(`(?i)(^|[./])(redis|aioredis|memcache|pymemcache|ioredis|go-redis|redis-rs|bb8_redis|deadpool_redis)`)},
	{"queue", regexp.MustCompile(`(?i)(kafka|confluent_kafka|aiokafka|kafkajs|sarama|rdkafka|pika|aio_pika|amqp|lapin|celery|\.delay$|\.apply_async$|sqs|pubsub|nats|bullmq|rabbit)`)},
	{"sleep", regexp.MustCompile(`(^|[./:])(sleep|Sleep|setTimeout|delay)$`)},
	{"subprocess", regexp.MustCompile(`(^|[./:])(subprocess\.(run|call|check_output|Popen)|os\.system|child_process|exec\.Command|Command::new|spawn|execSync)`)},
	{"file", regexp.MustCompile(`^(open|builtins\.open|io\.open|codecs\.open|gzip\.open|aiofiles\.open)$|(^|[./])Path\.(open|read_text|read_bytes|write_text|write_bytes)$|(^|[./])(tarfile|zipfile|ZipFile|shelve|dbm)\.(open|ZipFile)$|(^|[./])fs(\.promises)?\.(open|readFile|writeFile|appendFile)$|(^|[./:])(os\.Open|os\.Create|os\.ReadFile|os\.WriteFile|readFile|writeFile|readFileSync|writeFileSync|File::open|File::create|fs::read|fs::write|read_to_string)$`)},
}

type fnRef struct {
	file int
	site int
}

// LinkCalls adds cross-function facts to every file of the index.
func LinkCalls(idx *Index) {
	if idx == nil {
		return
	}
	goModules := map[string]string{} // module path -> project folder
	for _, p := range idx.Projects {
		if p.Module != "" {
			goModules[p.Module] = p.Path
		}
	}
	// effects: what an outbound call does, by the callee's name (http, db,
	// cache, queue, sleep, lock, file, subprocess). Calls into the
	// repository's own code get [] here and their real effects as
	// target_effects below.
	for fi := range idx.Files {
		for si := range idx.Files[fi].Sites {
			if s := &idx.Files[fi].Sites[si]; s.Kind == SiteCall {
				s.Facts["effects"] = []any{}
			}
		}
	}
	// Function table: by file and name/qualname; by module key.
	byFile := map[int]map[string]fnRef{}
	byDir := map[string]map[string][]fnRef{} // Go package folder -> name -> functions
	modKey := map[string]int{}               // module key -> file index
	for fi := range idx.Files {
		f := &idx.Files[fi]
		names := map[string]fnRef{}
		for si := range f.Sites {
			s := &f.Sites[si]
			if s.Kind != SiteFunction {
				continue
			}
			ref := fnRef{fi, si}
			n, q := str(s.Facts["name"]), str(s.Facts["qualname"])
			if q == "" {
				q = str(s.Facts["qualified"])
			}
			if q != "" {
				names[q] = ref
			}
			if n != "" {
				if _, taken := names[n]; !taken || q == n {
					names[n] = ref
				}
			}
			if f.Language == "go" {
				d := path.Dir(f.Path)
				if byDir[d] == nil {
					byDir[d] = map[string][]fnRef{}
				}
				byDir[d][n] = append(byDir[d][n], ref)
			}
		}
		byFile[fi] = names
		for _, k := range moduleKeys(f) {
			modKey[k] = fi
		}
	}

	resolvePyReexports(idx, modKey)

	site := func(r fnRef) *Site { return &idx.Files[r.file].Sites[r.site] }
	fnsOf := make([][]int, len(idx.Files)) // function site indexes per file
	for fi := range idx.Files {
		for si := range idx.Files[fi].Sites {
			if idx.Files[fi].Sites[si].Kind == SiteFunction {
				fnsOf[fi] = append(fnsOf[fi], si)
			}
		}
	}
	enclosing := func(fi, line int) (fnRef, bool) {
		best, ok := fnRef{}, false
		for _, si := range fnsOf[fi] {
			s := &idx.Files[fi].Sites[si]
			if line >= s.Line && line <= s.EndLine {
				if !ok || s.Line >= site(best).Line {
					best, ok = fnRef{fi, si}, true
				}
			}
		}
		return best, ok
	}

	resolve := func(fi int, call map[string]any) (fnRef, bool) {
		f := &idx.Files[fi]
		callee := str(call["callee"])
		name := str(call["name"])
		recv := str(call["receiver"])
		resolved, _ := call["resolved"].(bool)
		// Same file: plain names, and self./this. methods of the same class.
		if !resolved || callee == name {
			if r, ok := byFile[fi][callee]; ok {
				return r, true
			}
		}
		// A method called through an instance resolves to Class.method
		// (`a = Agent(); a.run()`); a same-file qualname is unambiguous.
		if strings.Contains(callee, ".") {
			if r, ok := byFile[fi][callee]; ok {
				return r, true
			}
		}
		if recv == "self" || recv == "this" || recv == "cls" || strings.HasPrefix(callee, "Self::") || strings.HasPrefix(callee, "self::") {
			if enc, ok := enclosing(fi, int(asInt(call["line"]))); ok {
				q := str(site(enc).Facts["qualname"])
				if q == "" {
					q = str(site(enc).Facts["qualified"])
				}
				if i := strings.LastIndexAny(q, ".:"); i > 0 {
					cls := strings.TrimRight(q[:i], ":")
					for _, sep := range []string{".", "::"} {
						if r, ok := byFile[fi][cls+sep+name]; ok {
							return r, true
						}
					}
				}
			}
		}
		switch f.Language {
		case "go":
			if !strings.Contains(callee, ".") {
				// Same package: any file in the same folder.
				if rs := byDir[path.Dir(f.Path)][callee]; len(rs) == 1 {
					return rs[0], true
				}
			}
			for mod, dir := range goModules {
				if strings.HasPrefix(callee, mod+"/") || strings.HasPrefix(callee, mod+".") {
					rest := strings.TrimPrefix(callee, mod)
					rest = strings.TrimPrefix(rest, "/")
					i := strings.LastIndex(rest, ".")
					if i < 0 {
						continue
					}
					pkg, fn := rest[:i], rest[i+1:]
					d := path.Join(dir, pkg)
					if dir == "" {
						d = pkg
					}
					if rs := byDir[d][fn]; len(rs) == 1 {
						return rs[0], true
					}
				}
			}
		default:
			// Module-qualified: split callee into module key + function name.
			c := strings.ReplaceAll(callee, "::", ".")
			c = strings.TrimPrefix(c, "crate.")
			c = strings.TrimPrefix(c, ".")
			if f.Language == "javascript" || f.Language == "typescript" {
				c = jsModulePath(f.Path, callee)
			} else if strings.HasPrefix(callee, ".") && f.Language == "python" {
				c = pyRelative(f.Path, callee)
			}
			// Try every split, longest module first, so a method of an
			// imported class resolves too: pkg.mod.Class.method is module
			// pkg.mod and qualname Class.method.
			for i := strings.LastIndex(c, "."); i > 0; i = strings.LastIndex(c[:i], ".") {
				mod, fn := c[:i], c[i+1:]
				if t, ok := modKey[mod]; ok {
					if r, ok := byFile[t][fn]; ok {
						return r, true
					}
				}
			}
		}
		return fnRef{}, false
	}

	// Edges and own effects.
	type node struct {
		effects map[string]bool
		reaches map[string]bool // external callees
		out     []fnRef
		callers int
		route   bool
	}
	nodes := map[fnRef]*node{}
	get := func(r fnRef) *node {
		if nodes[r] == nil {
			nodes[r] = &node{effects: map[string]bool{}, reaches: map[string]bool{}}
		}
		return nodes[r]
	}
	type link struct {
		call   *Site
		target fnRef
	}
	var links []link
	for fi := range idx.Files {
		f := &idx.Files[fi]
		for si := range f.Sites {
			s := &f.Sites[si]
			if s.Kind == SiteFunction {
				n := get(fnRef{fi, si})
				if r, ok := s.Facts["route"].(map[string]any); ok && r != nil {
					n.route = true
				}
				if s.Facts["is_route"] == true {
					n.route = true
				}
				continue
			}
			enc, ok := enclosing(fi, s.Line)
			if !ok {
				continue
			}
			n := get(enc)
			switch s.Kind {
			case SiteSQL:
				n.effects["db"] = true
			case SiteModelCall:
				n.effects["model"] = true
			case SiteCall:
				if s.Facts["line"] == nil {
					s.Facts["line"] = int64(s.Line)
				}
				// A call into the repository's own code gets its effects from
				// that code (the closure below), never from its name:
				// confluent_kafka's own parse_json is not a queue call.
				t, ok := resolve(fi, s.Facts)
				if !ok {
					eff := callEffects(s.Facts)
					for _, e := range eff {
						n.effects[e] = true
					}
					l := make([]any, len(eff))
					for i, e := range eff {
						l[i] = e
					}
					s.Facts["effects"] = l
				}
				if acquireOnReceiver.MatchString(str(s.Facts["name"])) && str(s.Facts["assigned_to"]) == "" {
					n.effects["lock"] = true
				}
				if ok && t != enc {
					links = append(links, link{s, t})
					n.out = append(n.out, t)
					get(t).callers++
				} else if !ok {
					if c := str(s.Facts["callee"]); c != "" && len(n.reaches) < 200 {
						n.reaches[c] = true
					}
				}
			}
		}
	}
	// Transitive closure, bounded in depth.
	closure := func(start fnRef) (map[string]bool, map[string]bool) {
		eff, reach := map[string]bool{}, map[string]bool{}
		seen := map[fnRef]bool{start: true}
		frontier := []fnRef{start}
		for depth := 0; depth <= maxCallDepth && len(frontier) > 0; depth++ {
			var next []fnRef
			for _, r := range frontier {
				n := get(r)
				for e := range n.effects {
					eff[e] = true
				}
				for c := range n.reaches {
					if len(reach) < 100 {
						reach[c] = true
					}
				}
				for _, o := range n.out {
					if !seen[o] {
						seen[o] = true
						next = append(next, o)
					}
				}
			}
			frontier = next
		}
		return eff, reach
	}
	// Route reachability, and reachability from a route served by several
	// threads at once: every route in Go, Rust and Java; a plain (not async)
	// route in Python, which frameworks run in a thread pool. JavaScript and
	// async Python routes share one thread, so code reached only from them
	// cannot race between requests.
	threaded := func(r fnRef) bool {
		switch idx.Files[r.file].Language {
		case "go", "rust", "java":
			return true
		case "python":
			return site(r).Facts["async"] != true
		}
		return false
	}
	reachFrom := func(only func(fnRef) bool) map[fnRef]bool {
		from := map[fnRef]bool{}
		for r, n := range nodes {
			if !n.route || !only(r) {
				continue
			}
			frontier := []fnRef{r}
			from[r] = true
			for depth := 0; depth <= maxCallDepth && len(frontier) > 0; depth++ {
				var next []fnRef
				for _, x := range frontier {
					for _, o := range get(x).out {
						if !from[o] {
							from[o] = true
							next = append(next, o)
						}
					}
				}
				frontier = next
			}
		}
		return from
	}
	fromRoute := reachFrom(func(fnRef) bool { return true })
	fromThreaded := reachFrom(threaded)
	// Write facts.
	for r, n := range nodes {
		s := site(r)
		eff, _ := closure(r)
		var locals []any
		for _, o := range n.out {
			q := str(site(o).Facts["qualname"])
			if q == "" {
				q = str(site(o).Facts["qualified"])
			}
			locals = append(locals, idx.Files[o.file].Path+":"+q)
		}
		s.Facts["effects"] = sortedSet(n.effects)
		s.Facts["reaches_effects"] = sortedSet(eff)
		s.Facts["calls_local"] = orEmptyAny(dedupe(locals))
		s.Facts["callers"] = int64(n.callers)
		s.Facts["reachable_from_route"] = fromRoute[r]
	}
	for _, l := range links {
		t := site(l.target)
		eff, reach := closure(l.target)
		q := str(t.Facts["qualname"])
		if q == "" {
			q = str(t.Facts["qualified"])
		}
		l.call.Facts["target"] = map[string]any{"file": idx.Files[l.target.file].Path, "function": q, "line": int64(t.Line)}
		l.call.Facts["target_effects"] = sortedSet(eff)
		l.call.Facts["target_reaches"] = sortedSet(reach)
	}
	// try_effects: what a try block does, directly or through the local
	// functions it calls, so a handler that swallows errors is judged by the
	// work it guards (a model call two helpers down), not by library names.
	for fi := range idx.Files {
		f := &idx.Files[fi]
		for si := range f.Sites {
			ex := &f.Sites[si]
			if ex.Kind != SiteExcept {
				continue
			}
			from, to := asInt(ex.Facts["try_line"]), asInt(ex.Facts["try_end_line"])
			if from == 0 || to < from {
				continue
			}
			eff := map[string]bool{}
			for sj := range f.Sites {
				c := &f.Sites[sj]
				if int64(c.Line) < from || int64(c.Line) > to {
					continue
				}
				switch c.Kind {
				case SiteModelCall:
					eff["model"] = true
				case SiteSQL:
					eff["db"] = true
				case SiteCall:
					if _, local := c.Facts["target"]; !local {
						for _, e := range callEffects(c.Facts) {
							eff[e] = true
						}
					}
					if te, ok := c.Facts["target_effects"].([]any); ok {
						for _, e := range te {
							if es, ok := e.(string); ok {
								eff[es] = true
							}
						}
					}
				}
			}
			ex.Facts["try_effects"] = sortedSet(eff)
		}
	}
	for fi := range idx.Files {
		for si := range idx.Files[fi].Sites {
			s := &idx.Files[fi].Sites[si]
			if s.Kind == SiteFunction {
				continue
			}
			inRoute := s.Facts["in_route"] == true
			inThreaded := false
			if enc, ok := enclosing(fi, s.Line); ok {
				inRoute = inRoute || fromRoute[enc]
				inThreaded = fromThreaded[enc]
			}
			s.Facts["in_route_path"] = inRoute
			s.Facts["in_threaded_route_path"] = inThreaded
		}
	}
}

func callEffects(f map[string]any) []string {
	callee := str(f["callee"])
	rtype := str(f["receiver_type"])
	out := effectsByName(callee, rtype)
	if v, _ := f["sql_verb"].(string); v != "" {
		out = append(out[:len(out):len(out)], "db")
	}
	return out
}

// effectCache remembers effectsByName: the same callee names come up again
// and again (once per site, and once per try block around it), and matching
// them against every effect pattern was a large share of indexing time.
var (
	effectMu    sync.Mutex
	effectCache = map[string][]string{}
)

var servedRequest = regexp.MustCompile(`^net/http\.(Request|ResponseWriter|Header)\.`)

// effectCacheMax bounds the cache for long-running engines.
const effectCacheMax = 100_000

func effectsByName(callee, rtype string) []string {
	key := callee + "\x00" + rtype
	effectMu.Lock()
	if v, ok := effectCache[key]; ok {
		effectMu.Unlock()
		return v
	}
	effectMu.Unlock()
	var out []string
	// Methods of the request being served (r.URL.Query().Get, r.Header.Get,
	// w.Write) live in net/http too, but they are not outbound calls.
	inbound := servedRequest.MatchString(callee)
	for _, p := range effectPatterns {
		if inbound && p.effect == "http" {
			continue
		}
		if p.re.MatchString(callee) || p.re.MatchString(normCallee(callee)) || (rtype != "" && p.effect != "sleep" && p.re.MatchString(rtype)) {
			out = append(out, p.effect)
		}
	}
	effectMu.Lock()
	if len(effectCache) >= effectCacheMax {
		effectCache = map[string][]string{}
	}
	effectCache[key] = out
	effectMu.Unlock()
	return out
}

// moduleKeys are the dotted names a file can be imported as.
func moduleKeys(f *File) []string {
	p := f.Path
	switch f.Language {
	case "python":
		m := strings.TrimSuffix(p, ".py")
		m = strings.TrimSuffix(m, "/__init__")
		keys := []string{strings.ReplaceAll(m, "/", ".")}
		// src/ layouts import without the src prefix.
		if strings.HasPrefix(m, "src/") {
			keys = append(keys, strings.ReplaceAll(strings.TrimPrefix(m, "src/"), "/", "."))
		}
		return keys
	case "javascript", "typescript":
		m := p
		for _, ext := range []string{".tsx", ".ts", ".jsx", ".js", ".mjs", ".cjs", ".mts", ".cts"} {
			m = strings.TrimSuffix(m, ext)
		}
		m = strings.TrimSuffix(m, "/index")
		return []string{m}
	case "rust":
		m := strings.TrimSuffix(p, ".rs")
		m = strings.TrimSuffix(m, "/mod")
		if i := strings.Index(m, "src/"); i >= 0 {
			m = m[i+4:]
		}
		if m == "main" || m == "lib" {
			return []string{""}
		}
		return []string{strings.ReplaceAll(m, "/", ".")}
	}
	return nil
}

// jsModulePath turns "./db.getUser" seen in web/api.ts into "web/db.getUser".
func jsModulePath(file, callee string) string {
	if !strings.HasPrefix(callee, ".") {
		return callee
	}
	i := strings.LastIndex(callee, ".")
	if i <= 0 {
		return callee
	}
	mod, fn := callee[:i], callee[i+1:]
	for _, ext := range []string{".js", ".ts", ".mjs", ".cjs", ".jsx", ".tsx"} {
		mod = strings.TrimSuffix(mod, ext)
	}
	full := path.Clean(path.Join(path.Dir(file), mod))
	full = strings.TrimSuffix(full, "/index")
	return full + "." + fn
}

// pyRelative turns ".util.go" seen in shop/app.py into "shop.util.go".
func pyRelative(file, callee string) string {
	dots := len(callee) - len(strings.TrimLeft(callee, "."))
	pkg := path.Dir(file)
	for i := 1; i < dots; i++ {
		pkg = path.Dir(pkg)
	}
	rest := strings.TrimLeft(callee, ".")
	base := strings.ReplaceAll(pkg, "/", ".")
	if base == "." || base == "" {
		return rest
	}
	return base + "." + rest
}

func asInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	}
	return 0
}

func sortedSet(m map[string]bool) []any {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]any, len(keys))
	for i, k := range keys {
		out[i] = k
	}
	return out
}

func dedupe(in []any) []any {
	seen := map[any]bool{}
	var out []any
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func orEmptyAny(v []any) []any {
	if v == nil {
		return []any{}
	}
	return v
}
