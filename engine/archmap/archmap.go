// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package archmap works out the architecture of a scanned repository from its
// code index: the user interface, the API and its route groups, the code
// behind them, the databases and services they use, and the build tools and
// tests every release goes through. It is made while a branch scan still has
// the index and kept with the scan, so findings can be shown on it after the
// code is deleted. It holds names, paths and line ranges, never code.
//
// Everything here is deterministic. A connection the code does not state
// outright is marked Inferred and drawn dotted, never asserted.
package archmap

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/indexer"
)

// Version is the map's format.
const Version = 1

// Tiers, from the person using the system down to what it stores, then what
// every release goes through.
const (
	TierUI       = "ui"
	TierEntry    = "entry"
	TierRoutes   = "routes"
	TierCode     = "code"
	TierData     = "data"
	TierDelivery = "delivery"
)

// Delivery nodes: they do not serve production, but reach it through releases.
const (
	BuildNode = "delivery:build"
	TestsNode = "delivery:tests"
)

// Node is one component.
type Node struct {
	ID    string `json:"id"`
	Tier  string `json:"tier"`
	Label string `json:"label"`
	Sub   string `json:"sub,omitempty"`
	// Size orders components that have no findings: files or routes.
	Size int `json:"size,omitempty"`
}

// Edge is one connection. Inferred ones are likely but not stated in the code.
type Edge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Inferred bool   `json:"inferred,omitempty"`
}

// Span says which component a line range of a file belongs to, for files that
// hold several (one server file with every route).
type Span struct {
	File string `json:"file"`
	From int    `json:"from"`
	To   int    `json:"to"`
	Node string `json:"node"`
}

// Claim is one sentence about what findings mean for the system, written by
// the customer's own model and kept only when it cites real findings.
type Claim struct {
	Aspect   string   `json:"aspect"` // "scalability" or "reliability"
	Text     string   `json:"text"`
	Findings []string `json:"findings"`
}

// Map is a repository's architecture.
type Map struct {
	Version int               `json:"version"`
	Nodes   []Node            `json:"nodes"`
	Edges   []Edge            `json:"edges"`
	Files   map[string]string `json:"files"` // file → component
	Spans   []Span            `json:"spans,omitempty"`
	Claims  []Claim           `json:"claims,omitempty"`
}

// Place returns the component a finding's code belongs to, or "".
func (m *Map) Place(file string, line int) string {
	best, width := "", 0
	for _, s := range m.Spans {
		if s.File == file && line >= s.From && line <= s.To && (best == "" || s.To-s.From < width) {
			best, width = s.Node, s.To-s.From
		}
	}
	if best != "" {
		return best
	}
	return m.Files[file]
}

// Node returns a component by id, or nil.
func (m *Map) Node(id string) *Node {
	for i := range m.Nodes {
		if m.Nodes[i].ID == id {
			return &m.Nodes[i]
		}
	}
	return nil
}

var (
	uiImport = regexp.MustCompile(`^(react|react-dom|react-native|vue|svelte|preact|solid-js|next)(/|$)|^@angular/|^@remix-run/react`)
	toolConf = regexp.MustCompile(`(?i)^(\.?(craco|webpack[\w.-]*|vite|vitest|rollup|babel|next|nuxt|svelte|astro|postcss|tailwind|jest|eslint|prettier|metro|esbuild|tsup|playwright|cypress|karma|gatsby)([.-]config|rc)[\w.]*\.[cm]?[jt]s|gulpfile\.[cm]?[jt]s|gruntfile\.js|noxfile\.py|setup\.py|fabfile\.py)$`)
	bundler  = regexp.MustCompile(`(?i)^\.?(craco|webpack|vite|rollup|babel|metro|esbuild|gatsby)`)
	toolDirs = map[string]bool{"scripts": true, "tools": true, "tooling": true, "build-tools": true, "ci": true, "hack": true, "dev": true}
	mongoOp  = regexp.MustCompile(`\.(find_one|find_one_and_\w+|insert_one|insert_many|update_one|update_many|replace_one|delete_one|delete_many|aggregate|count_documents|bulk_write)$`)
)

// tech names a dependency from the library that reaches it.
var tech = []struct {
	effect, label string
	re            *regexp.Regexp
}{
	{"db", "MongoDB", regexp.MustCompile(`(?i)^(motor|pymongo|mongoose|mongodb|beanie|mongoengine)([./]|$)|go\.mongodb\.org/`)},
	{"db", "PostgreSQL", regexp.MustCompile(`(?i)^(psycopg2?|asyncpg|pg|postgres|tokio_postgres)([./]|$)|/(pgx|lib/pq)`)},
	{"db", "MySQL", regexp.MustCompile(`(?i)^(pymysql|mysql2?|aiomysql|MySQLdb)([./]|$)|go-sql-driver/mysql`)},
	{"db", "SQLite", regexp.MustCompile(`(?i)^(sqlite3|aiosqlite|better-sqlite3|rusqlite)([./]|$)|go-sqlite3`)},
	{"db", "Supabase", regexp.MustCompile(`(?i)^(@supabase/|supabase([./]|$))`)},
	{"db", "Firebase", regexp.MustCompile(`(?i)^(firebase|firebase-admin|firebase_admin)([./]|$)`)},
	{"db", "Database", regexp.MustCompile(`(?i)^(sqlalchemy|django\.db|peewee|tortoise|@prisma/client|typeorm|sequelize|knex|sqlx|diesel|sea_orm|database/sql)([./]|$)|gorm\.io`)},
	{"cache", "Redis", regexp.MustCompile(`(?i)^(redis|aioredis|ioredis)([./]|$)|go-redis`)},
	{"cache", "Memcached", regexp.MustCompile(`(?i)^(memcache|pymemcache|memcached)([./]|$)|gomemcache`)},
	{"queue", "Kafka", regexp.MustCompile(`(?i)^(kafka|aiokafka|confluent_kafka|kafkajs|rdkafka)([./]|$)|/(sarama|kafka-go)`)},
	{"queue", "RabbitMQ", regexp.MustCompile(`(?i)^(pika|aio_pika|amqplib|lapin)([./]|$)|amqp091`)},
	{"queue", "Task queue", regexp.MustCompile(`(?i)^(celery|rq|dramatiq|arq|bullmq|bull)([./]|$)`)},
	{"file", "Object storage", regexp.MustCompile(`(?i)^(boto3|@aws-sdk/client-s3|google\.cloud\.storage|@google-cloud/storage|minio)([./]|$)`)},
}

var genericName = map[string]string{"db": "Database", "cache": "Cache", "queue": "Queue", "http": "External APIs", "model": "AI provider", "file": "File storage"}

func str(v any) string { s, _ := v.(string); return s }

func strs(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// fnKey names a function the way calls_local does.
func fnNames(s *indexer.Site) []string {
	var out []string
	for _, k := range []string{"qualname", "qualified", "name"} {
		if n := str(s.Facts[k]); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// webCall is one HTTP request the user interface makes.
type webCall struct{ method, path string }

type fn struct {
	file  int
	site  *indexer.Site
	calls []*fn
	web   []webCall
	hosts []string
}

type builder struct {
	idx    *indexer.Index
	files  map[string]int
	role   []string // "test", "build" or "run"
	loader map[int]string
	deps   [][]int // file → files it imports
	ui     []bool
	fns    [][]*fn // by file
	byName map[string]*fn
	nodes  map[string]*Node
	order  []string
	edges  map[[2]string]bool // → stated (not inferred)
	m      *Map
}

// Build returns the architecture of an indexed repository, or nil when the
// index holds no code.
func Build(idx *indexer.Index) *Map {
	if idx == nil || len(idx.Files) == 0 {
		return nil
	}
	b := &builder{idx: idx, files: map[string]int{}, loader: map[int]string{}, byName: map[string]*fn{}, nodes: map[string]*Node{}, edges: map[[2]string]bool{},
		m: &Map{Version: Version, Files: map[string]string{}}}
	for i, f := range idx.Files {
		b.files[f.Path] = i
	}
	b.functions()
	b.imports()
	b.roles()
	b.findUI()
	b.place()
	b.connect()
	for _, id := range b.order {
		b.m.Nodes = append(b.m.Nodes, *b.nodes[id])
	}
	for e, stated := range b.edges {
		b.m.Edges = append(b.m.Edges, Edge{From: e[0], To: e[1], Inferred: !stated})
	}
	sort.Slice(b.m.Edges, func(i, j int) bool {
		x, y := b.m.Edges[i], b.m.Edges[j]
		return x.From < y.From || x.From == y.From && x.To < y.To
	})
	if len(b.m.Nodes) == 0 {
		return nil
	}
	return b.m
}

func (b *builder) functions() {
	b.fns = make([][]*fn, len(b.idx.Files))
	for i := range b.idx.Files {
		f := &b.idx.Files[i]
		for j := range f.Sites {
			if f.Sites[j].Kind != indexer.SiteFunction {
				continue
			}
			x := &fn{file: i, site: &f.Sites[j]}
			b.fns[i] = append(b.fns[i], x)
			for _, n := range fnNames(x.site) {
				if k := f.Path + ":" + n; b.byName[k] == nil {
					b.byName[k] = x
				}
			}
		}
	}
	for i := range b.fns {
		for _, x := range b.fns[i] {
			for _, c := range strs(x.site.Facts["calls_local"]) {
				if t := b.byName[c]; t != nil && t != x {
					x.calls = append(x.calls, t)
				}
			}
		}
	}
	for i := range b.idx.Files {
		f := &b.idx.Files[i]
		for j := range f.Sites {
			s := &f.Sites[j]
			if s.Kind != indexer.SiteCall || !has(strs(s.Facts["effects"]), "http") {
				continue
			}
			x := b.enclosing(i, s.Line)
			target := str(s.Facts["first_string"])
			if x == nil || target == "" {
				continue
			}
			if u, err := url.Parse(target); err == nil && u.Host != "" {
				if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && !strings.Contains(h, "?") {
					x.hosts = append(x.hosts, h)
				}
				target = u.Path
			}
			x.web = append(x.web, webCall{method: verb(s), path: target})
		}
	}
}

func verb(s *indexer.Site) string {
	switch n := strings.ToUpper(str(s.Facts["name"])); n {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
		return n
	}
	return "" // fetch and request take it as an option
}

func (b *builder) enclosing(file, line int) *fn {
	var best *fn
	for _, x := range b.fns[file] {
		if line >= x.site.Line && line <= x.site.EndLine && (best == nil || x.site.Line >= best.site.Line) {
			best = x
		}
	}
	return best
}

func has(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func script(lang string) bool { return lang == "javascript" || lang == "typescript" }

// imports links each file to the repository's own files it imports or calls.
func (b *builder) imports() {
	b.deps = make([][]int, len(b.idx.Files))
	for i := range b.idx.Files {
		f := &b.idx.Files[i]
		seen := map[int]bool{i: true}
		add := func(j int, ok bool) {
			if ok && !seen[j] {
				seen[j] = true
				b.deps[i] = append(b.deps[i], j)
			}
		}
		for _, m := range strs(f.Facts["imports"]) {
			if script(f.Language) {
				add(b.scriptModule(f.Path, m))
			} else if f.Language == "python" {
				add(b.pythonModule(f.Path, m))
			}
		}
		for _, x := range b.fns[i] {
			for _, t := range x.calls {
				add(t.file, true)
			}
		}
	}
}

func (b *builder) scriptModule(from, m string) (int, bool) {
	var bases []string
	switch {
	case strings.HasPrefix(m, "."):
		bases = []string{path.Join(path.Dir(from), m)}
	case strings.HasPrefix(m, "@/"), strings.HasPrefix(m, "~/"):
		for d := path.Dir(from); ; d = path.Dir(d) {
			bases = append(bases, path.Join(d, m[2:]), path.Join(d, "src", m[2:]))
			if d == "." || d == "/" {
				break
			}
		}
	default:
		return 0, false
	}
	for _, p := range bases {
		for _, ext := range []string{"", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts", "/index.js", "/index.jsx", "/index.ts", "/index.tsx"} {
			if j, ok := b.files[p+ext]; ok {
				return j, true
			}
		}
	}
	return 0, false
}

func (b *builder) pythonModule(from, m string) (int, bool) {
	parts := strings.Split(strings.TrimLeft(m, "."), ".")
	for d := path.Dir(from); ; d = path.Dir(d) {
		for k := len(parts); k > 0; k-- {
			p := path.Join(d, path.Join(parts[:k]...))
			for _, ext := range []string{".py", "/__init__.py"} {
				if j, ok := b.files[p+ext]; ok {
					return j, true
				}
			}
		}
		if d == "." || d == "/" {
			return 0, false
		}
	}
}

func (b *builder) serves(i int) bool {
	f := b.idx.Files[i]
	for _, x := range b.fns[i] {
		if routeOf(x.site) != "" {
			return true
		}
	}
	return f.Facts["is_server"] == true
}

// roles decides how each file reaches production: it runs there, it takes part
// in the build, or it is a test. A plugin, script or helper counts as running
// there as soon as code that does imports it, whatever its folder is called.
func (b *builder) roles() {
	n := len(b.idx.Files)
	b.role = make([]string, n)
	conf := map[string]string{} // folder → its tool configuration
	for i, f := range b.idx.Files {
		if toolConf.MatchString(path.Base(f.Path)) {
			b.role[i] = "build"
			if bundler.MatchString(path.Base(f.Path)) {
				conf[path.Dir(f.Path)] = path.Base(f.Path)
			}
		} else if indexer.IsTestPath(f.Path) || f.Facts["is_test"] == true {
			b.role[i] = "test"
		}
	}
	// What a tool configuration loads, directly or not.
	for i := range b.idx.Files {
		if b.role[i] != "build" {
			continue
		}
		by := path.Base(b.idx.Files[i].Path)
		queue := append([]int(nil), b.deps[i]...)
		for len(queue) > 0 {
			j := queue[0]
			queue = queue[1:]
			if b.loader[j] != "" || b.role[j] != "" {
				continue
			}
			b.loader[j] = by
			queue = append(queue, b.deps[j]...)
		}
	}
	tool := func(i int) bool {
		if b.loader[i] != "" {
			return true
		}
		p := b.idx.Files[i].Path
		dir := ""
		for _, seg := range strings.Split(path.Dir(p), "/") {
			if seg == "src" {
				return false
			}
			if toolDirs[seg] {
				return true
			}
			// plugins/ beside a bundler's configuration holds that build's
			// plugins; beside a server's own code it does not.
			at := dir
			if at == "" {
				at = "."
			}
			if c := conf[at]; seg == "plugins" && c != "" {
				b.loader[i] = c
				return true
			}
			dir = path.Join(dir, seg)
		}
		return false
	}
	var queue []int
	for i := range b.idx.Files {
		if b.role[i] == "" && !tool(i) {
			b.role[i] = "run"
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		for _, j := range b.deps[i] {
			if b.role[j] == "" {
				b.role[j] = "run"
				queue = append(queue, j)
			}
		}
	}
	for i := range b.role {
		if b.role[i] == "" {
			b.role[i] = "build"
		}
	}
}

// root is the project a file belongs to: its manifest's folder, else its first
// folder.
func (b *builder) root(p string) string {
	best, found := "", false
	for _, pr := range b.idx.Projects {
		if pr.Path == "" || strings.HasPrefix(p, pr.Path+"/") {
			if !found || len(pr.Path) > len(best) {
				best, found = pr.Path, true
			}
		}
	}
	if found {
		return best
	}
	if i := strings.Index(p, "/"); i > 0 {
		return p[:i]
	}
	return ""
}

func (b *builder) findUI() {
	b.ui = make([]bool, len(b.idx.Files))
	roots, draws := map[string]bool{}, map[int]bool{}
	for i, f := range b.idx.Files {
		if b.role[i] != "run" || !script(f.Language) {
			continue
		}
		for _, m := range strs(f.Facts["imports"]) {
			if uiImport.MatchString(m) {
				roots[b.root(f.Path)], draws[i] = true, true
			}
		}
	}
	for i, f := range b.idx.Files {
		if b.role[i] != "run" || !script(f.Language) || !roots[b.root(f.Path)] || b.serves(i) {
			continue
		}
		b.ui[i] = true
		if draws[i] {
			continue
		}
		for _, x := range b.fns[i] { // a server-side helper in the same project
			for _, e := range strs(x.site.Facts["effects"]) {
				if e == "db" || e == "cache" || e == "queue" {
					b.ui[i] = false
				}
			}
		}
	}
}

func (b *builder) node(id, tier, label string) *Node {
	n := b.nodes[id]
	if n == nil {
		n = &Node{ID: id, Tier: tier, Label: label}
		b.nodes[id] = n
		b.order = append(b.order, id)
	}
	return n
}

func (b *builder) link(from, to string, stated bool) {
	if from == "" || to == "" || from == to {
		return
	}
	k := [2]string{from, to}
	b.edges[k] = b.edges[k] || stated
}

func routeOf(s *indexer.Site) string {
	r, _ := s.Facts["route"].(map[string]any)
	if r == nil {
		return ""
	}
	return strings.TrimSpace(str(r["method"])+" ") + " " + str(r["path"])
}

func routeParts(s *indexer.Site) (method string, segs []string) {
	m, p, _ := strings.Cut(routeOf(s), " ")
	return strings.ToUpper(m), segments(p)
}

// segments splits a path, with every parameter as "*".
func segments(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if i := strings.IndexAny(s, "?#"); i > 0 { // a query, not a parameter
			s = s[:i]
		}
		switch {
		case s == "":
			continue
		case strings.ContainsAny(s, "{}<>*?$") || strings.HasPrefix(s, ":"):
			s = "*"
		}
		out = append(out, strings.ToLower(s))
	}
	return out
}

var version = regexp.MustCompile(`^v\d+$`)

func routeGroup(segs []string) string {
	for _, s := range segs {
		if s != "api" && s != "*" && !version.MatchString(s) {
			return s
		}
	}
	return ""
}

// folder names a file's group: up to two folders below its project, without
// the ones that say nothing.
func folder(root, p string) string {
	p = strings.TrimPrefix(strings.TrimPrefix(p, root), "/")
	var keep []string
	for _, s := range strings.Split(path.Dir(p), "/") {
		if s != "." && s != "src" && s != "app" && s != "lib" && s != "internal" && len(keep) < 2 {
			keep = append(keep, s)
		}
	}
	return strings.Join(keep, "/")
}

func (b *builder) place() {
	files := map[string]int{}
	put := func(i int, n *Node) {
		b.m.Files[b.idx.Files[i].Path] = n.ID
		files[n.ID]++
		n.Size++
	}
	routes := map[string]int{}
	for i, f := range b.idx.Files {
		root := b.root(f.Path)
		switch {
		case b.role[i] == "test":
			put(i, b.node(TestsNode, TierDelivery, "Tests"))
		case b.role[i] == "build":
			n := b.node(BuildNode, TierDelivery, "Build tools")
			put(i, n)
			if l := b.loader[i]; l != "" && n.Sub == "" {
				n.Sub = "loaded by " + l
			}
		case b.ui[i]:
			g := folder(root, f.Path)
			label := g
			if g == "" {
				label = "App shell"
			}
			put(i, b.node("ui:"+root+":"+g, TierUI, label))
		case b.serves(i):
			label := "API"
			if root != "" && root != "." {
				label = "API · " + root
			}
			n := b.node("entry:"+root, TierEntry, label)
			put(i, n)
			if fw := str(f.Facts["framework"]); fw != "" && fw != "other" && n.Sub == "" {
				n.Sub = fw
			}
			b.routes(i, root, n.ID, routes)
		default:
			g := folder(root, f.Path)
			label := g
			if g == "" {
				g = path.Base(f.Path)
				label = g
			}
			put(i, b.node("code:"+root+":"+g, TierCode, label))
		}
	}
	for id, n := range b.nodes {
		what := count(files[id], "file")
		if r := routes[id]; r > 0 {
			what = count(r, "route")
			n.Size = r
		}
		if n.Sub != "" {
			what += " · " + n.Sub
		}
		n.Sub = what
	}
}

// routes places a server file's functions: handlers in their route group, and
// a helper in the group that uses it when only one does.
func (b *builder) routes(i int, root, entry string, total map[string]int) {
	used := map[*fn]map[string]bool{}
	for _, x := range b.fns[i] {
		if routeOf(x.site) == "" {
			continue
		}
		_, segs := routeParts(x.site)
		total[entry]++
		g := routeGroup(segs)
		if g == "" {
			continue // "/" and the like are the API itself
		}
		n := b.node("routes:"+root+":"+g, TierRoutes, "/"+g)
		total[n.ID]++
		b.link(entry, n.ID, true)
		walk(x, func(y *fn) {
			if y.file == i {
				if used[y] == nil {
					used[y] = map[string]bool{}
				}
				used[y][n.ID] = true
			}
		})
	}
	for _, x := range b.fns[i] {
		if len(used[x]) != 1 {
			continue
		}
		for id := range used[x] {
			b.m.Spans = append(b.m.Spans, Span{File: b.idx.Files[i].Path, From: x.site.Line, To: x.site.EndLine, Node: id})
		}
	}
}

const maxDepth = 6

func walk(x *fn, visit func(*fn)) {
	seen, level := map[*fn]bool{x: true}, []*fn{x}
	for d := 0; d <= maxDepth && len(level) > 0; d++ {
		var next []*fn
		for _, y := range level {
			visit(y)
			for _, t := range y.calls {
				if !seen[t] {
					seen[t] = true
					next = append(next, t)
				}
			}
		}
		level = next
	}
}

func (b *builder) nodeOf(x *fn) string {
	return b.m.Place(b.idx.Files[x.file].Path, x.site.Line)
}

func (b *builder) connect() {
	// Technologies each file imports, and those of the whole repository.
	byFile, all := make([]map[string]string, len(b.idx.Files)), map[string]map[string]bool{}
	for i, f := range b.idx.Files {
		byFile[i] = map[string]string{}
		if b.role[i] != "run" {
			continue
		}
		for _, m := range strs(f.Facts["imports"]) {
			for _, t := range tech {
				if t.re.MatchString(m) {
					if byFile[i][t.effect] == "" || byFile[i][t.effect] == genericName[t.effect] {
						byFile[i][t.effect] = t.label
					}
					if all[t.effect] == nil {
						all[t.effect] = map[string]bool{}
					}
					all[t.effect][t.label] = true
				}
			}
		}
	}
	name := func(i int, effect string) string {
		if l := byFile[i][effect]; l != "" {
			return l
		}
		if len(all[effect]) == 1 {
			for l := range all[effect] {
				return l
			}
		}
		return genericName[effect]
	}
	data := func(label string) string {
		id := "data:" + strings.ToLower(label)
		b.node(id, TierData, label)
		return id
	}
	entries := 0
	for _, n := range b.nodes {
		if n.Tier == TierEntry {
			entries++
		}
	}

	for i := range b.idx.Files {
		if b.role[i] != "run" || b.ui[i] {
			continue
		}
		stated := map[string]bool{}
		for _, x := range b.fns[i] {
			from := b.nodeOf(x)
			eff := map[string]bool{}
			for _, e := range strs(x.site.Facts["effects"]) {
				eff[e] = true
			}
			if name(i, "db") == "MongoDB" && !eff["db"] { // db.orders.find_one: the client is a module variable
				for _, c := range strs(x.site.Facts["calls"]) {
					eff["db"] = eff["db"] || mongoOp.MatchString(c)
				}
			}
			for _, e := range []string{"db", "cache", "queue", "model", "file"} {
				if eff[e] {
					stated[e] = true
					b.link(from, data(name(i, e)), true)
				}
			}
			if len(x.hosts) > 0 {
				for _, h := range x.hosts {
					b.link(from, data(h), true)
				}
			} else if eff["http"] {
				b.link(from, data(genericName["http"]), true)
			}
			for _, t := range x.calls {
				if b.role[t.file] == "run" && !b.ui[t.file] {
					if to := b.nodeOf(t); b.nodes[to] != nil && b.nodes[to].Tier == TierCode {
						b.link(from, to, true)
					}
				}
			}
		}
		// Imported but no call was recognised: likely used, so dotted.
		for e := range byFile[i] {
			if !stated[e] {
				b.link(b.m.Files[b.idx.Files[i].Path], data(name(i, e)), false)
			}
		}
	}
	b.connectUI(entries, data)
}

type route struct {
	method string
	segs   []string
	entry  string
}

// matches says a request can be for a route: the request may leave off the
// prefix the server mounts its routes under, or the other way round.
func (r route) matches(c webCall) bool {
	if r.method != "" && r.method != "ANY" && c.method != "" && r.method != c.method {
		return false
	}
	want, got := r.segs, segments(c.path)
	if len(got) > 0 && got[0] == "*" { // `${API}/orders`: the base address
		got = got[1:]
	}
	for len(got) > len(want) && (got[0] == "api" || version.MatchString(got[0])) {
		got = got[1:]
	}
	for len(want) > len(got) && (want[0] == "api" || version.MatchString(want[0])) {
		want = want[1:]
	}
	if len(got) != len(want) || len(want) == 0 {
		return false
	}
	named := false
	for i := range want {
		if want[i] != got[i] && want[i] != "*" && got[i] != "*" {
			return false
		}
		named = named || want[i] == got[i] && want[i] != "*"
	}
	return named
}

func (b *builder) connectUI(entries int, data func(string) string) {
	var routes []route
	only := ""
	for i := range b.idx.Files {
		if b.role[i] != "run" {
			continue
		}
		for _, x := range b.fns[i] {
			if routeOf(x.site) != "" {
				m, segs := routeParts(x.site)
				only = b.m.Files[b.idx.Files[i].Path]
				routes = append(routes, route{m, segs, only})
			}
		}
	}
	if only == "" {
		for _, id := range b.order {
			if b.nodes[id].Tier == TierEntry {
				only = id
			}
		}
	}
	for i := range b.idx.Files {
		if !b.ui[i] {
			continue
		}
		from := b.m.Files[b.idx.Files[i].Path]
		use := func(x *fn, direct bool) {
			for _, h := range x.hosts {
				b.link(from, data(h), direct)
			}
			for _, c := range x.web {
				hit := false
				for _, r := range routes {
					if r.matches(c) {
						b.link(from, r.entry, direct)
						hit = true
					}
				}
				switch {
				case hit || len(x.hosts) > 0:
				case entries == 1:
					b.link(from, only, false)
				case entries == 0:
					b.link(from, data("Backend API (not in this repository)"), false)
				}
			}
		}
		for _, x := range b.fns[i] {
			walk(x, func(y *fn) { use(y, true) })
		}
		// Through a client module whose methods are not resolved one by one.
		for _, j := range b.deps[i] {
			if b.ui[j] {
				for _, y := range b.fns[j] {
					use(y, false)
				}
			}
		}
	}
}
