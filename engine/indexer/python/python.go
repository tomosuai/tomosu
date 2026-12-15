// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package python indexes Python source with tree-sitter.
//
// It records neutral facts about calls, error handlers, loops, functions,
// missing-value branches and SQL strings. Names are resolved through imports
// and simple local assignments, so `rq.post(...)` after `import requests as rq`
// is reported as `requests.post`, and `s.get(...)` after
// `s = requests.Session()` as `requests.Session.get`. Python is dynamic, so
// resolution is best effort and says so (`resolved: false`).
package python

import (
	"errors"
	"github.com/tomosuai/tomosu/engine/indexer/errcheck"
	"github.com/tomosuai/tomosu/engine/indexer/spans"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tspython "github.com/tree-sitter/tree-sitter-python/bindings/go"

	"github.com/tomosuai/tomosu/engine/indexer"
)

func init() {
	indexer.Register("python", func() indexer.Language { return New() })
}

// Limits on what facts may carry, so an index never holds large source text.
const (
	maxFrag    = 120 // argument expressions, receivers
	maxString  = 300 // SQL and first-string arguments
	maxList    = 200 // entries in any list fact
	maxFileLen = 2 << 20
)

// Indexer is a Python indexer. Not safe for concurrent use.
type Indexer struct {
	p     *sitter.Parser
	kinds *kindTable
}

// New returns a Python indexer.
func New() *Indexer {
	p := sitter.NewParser()
	lang := sitter.NewLanguage(tspython.Language())
	if err := p.SetLanguage(lang); err != nil {
		panic("python grammar: " + err.Error())
	}
	return &Indexer{p: p, kinds: newKindTable(lang)}
}

// Name implements indexer.Language.
func (*Indexer) Name() string { return "python" }

// Extensions implements indexer.Language.
func (*Indexer) Extensions() []string { return []string{".py"} }

// Close implements indexer.Language.
func (ix *Indexer) Close() { ix.p.Close() }

// ErrTooLarge is returned for files the indexer skips by size.
var ErrTooLarge = errors.New("file too large to index")

// Index implements indexer.Language.
func (ix *Indexer) Index(p string, src []byte) (indexer.File, error) {
	f := indexer.File{Path: p, Language: "python", SHA256: indexer.Sum(src), Lines: strings.Count(string(src), "\n") + 1}
	if len(src) > maxFileLen {
		return f, ErrTooLarge
	}
	tree := ix.p.Parse(src, nil)
	if tree == nil {
		return f, errors.New("parser returned no tree")
	}
	root := copyTree(tree, src, ix.kinds)
	tree.Close()
	w := &walker{src: src, imports: map[string]string{}, pkg: packageOf(p)}
	w.fns = []*fnCtx{{vars: map[string]string{}, assigned: map[string]map[string]any{}}}
	w.fns[0].scope = w.scanScope(root, nil)
	w.collectImports(root)
	w.errors = countErrors(root)
	w.visit(root)
	shared := w.sharedState(root)

	mods := map[string]bool{}
	for _, target := range w.imports {
		mods[strings.SplitN(target, ".", 2)[0]] = true
		mods[target] = true
	}
	f.Facts = map[string]any{
		"path":           p,
		"language":       "python",
		"imports":        sortedKeys(mods),
		"is_test":        isTestPath(p),
		"has_main":       w.hasMain,
		"parse_errors":   int64(w.errors),
		"is_migration":   indexer.IsMigrationPath(p) || mods["alembic"] || mods["django.db.migrations"],
		"shared_state":   shared,
		"spawns_threads": mods["threading"] || mods["concurrent.futures"] || mods["multiprocessing"],
	}
	f.ParseErrors = w.errors
	f.Sites = w.sites
	f.Bindings = w.bindings
	indexer.AnnotateExitPaths(&f, true, false)
	indexer.AnnotateService(&f, indexer.PythonService)
	indexer.MarkSharedWrites(&f)
	indexer.AnnotateAgents(&f)
	errcheck.Annotate(&f, root, src, "python")
	spans.Annotate(&f, root, src, "python")
	return f, nil
}

func isTestPath(p string) bool { return indexer.IsTestPath(p) }

// inFormat reports whether a call's value goes into text: an f-string, a
// str.format or %-format, print, or a logging call. Such a value is shown,
// not stored or compared.
func (w *walker) inFormat(n *node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case "interpolation":
			return true
		case "binary_operator":
			if op := p.ChildByFieldName("operator"); op != nil && w.text(op) == "%" {
				if l := p.ChildByFieldName("left"); l != nil && l.Kind() == "string" {
					return true
				}
			}
		case "call":
			fn := p.ChildByFieldName("function")
			if fn == nil {
				continue
			}
			name := w.text(fn)
			if fn.Kind() == "attribute" {
				if a := fn.ChildByFieldName("attribute"); a != nil {
					name = w.text(a)
				}
			}
			switch name {
			case "format", "format_map", "print", "debug", "info", "warning", "warn", "error", "exception", "critical", "log", "secho", "echo":
				return true
			}
		case "expression_statement", "return_statement", "assignment", "augmented_assignment",
			"block", "function_definition", "class_definition", "module", "lambda":
			return false
		}
	}
	return false
}

type fnCtx struct {
	name, qual string
	async      bool
	route      bool
	vars       map[string]string         // local name -> resolved type/callee it was assigned from
	assigned   map[string]map[string]any // local name -> facts of the call that produced it
	ctor       map[string]ctorFacts      // local name -> keyword arguments of the call that produced it
	calls      []any                     // every resolved call in the function (excluding nested defs)
	callArgs   []any                     // the literal keyword values of those calls, where they pass any
	strings    []any                     // lowercased string literals in the function
	names      []any                     // identifiers used in the function
	scope      *indexer.Scope            // single-assignment literal names
}

type walker struct {
	pkg     string // the file's package (a/b/c.py -> a.b), for relative imports
	src     []byte
	imports map[string]string // local alias -> dotted import target
	// bindings records each import for the link pass (indexer.ImportBinding);
	// defDepth counts the def/class bodies collectImports is inside.
	bindings []indexer.ImportBinding
	defDepth int
	fns      []*fnCtx
	classes  []string
	// selfAttrs maps a class's dotted name to the attributes assigned on
	// self from a call (`self.client = httpx.Client()`), so a later method
	// resolves `self.client.get` to `httpx.Client.get`. Storing a client on
	// self in __init__ and using it in methods is the ordinary shape of
	// Python code; without this every check keyed on an outbound client
	// misses it.
	selfAttrs map[string]map[string]string
	selfCtor  map[string]map[string]ctorFacts // same keys: the producing call's keyword arguments
	loopDepth int
	compDepth int
	tryDepth  int
	excDepth  int
	withCalls map[uint]bool // start byte of calls used as context managers
	decCalls  map[uint]bool // start byte of calls used as decorators
	sites     []indexer.Site
	errors    int
	hasMain   bool
}

func (w *walker) text(n *node) string { return n.Utf8Text(w.src) }

func (w *walker) frag(n *node) string {
	return indexer.Truncate(collapse(w.text(n)), maxFrag)
}

var spaces = regexp.MustCompile(`\s+`)

func collapse(s string) string { return strings.TrimSpace(spaces.ReplaceAllString(s, " ")) }

func sameNode(a, b *node) bool { return a != nil && a == b }

func line(n *node) int { return int(n.Row()) + 1 }

func (w *walker) fn() *fnCtx { return w.fns[len(w.fns)-1] }

func (w *walker) symbol() string { return w.fn().qual }

func (w *walker) add(kind string, n *node, facts map[string]any) {
	w.sites = append(w.sites, indexer.Site{
		Kind: kind, Line: line(n), EndLine: int(n.EndRow()) + 1, Col: int(n.Col()) + 1,
		Symbol: w.symbol(), Facts: facts,
	})
}

func children(n *node) []*node { return n.Kids() }

func named(n *node) []*node { return n.NamedKids() }

// --- imports ---

func (w *walker) collectImports(n *node) {
	switch n.Kind() {
	case "import_statement":
		for _, c := range named(n) {
			switch c.Kind() {
			case "dotted_name":
				full := w.text(c)
				top := strings.SplitN(full, ".", 2)[0]
				w.imports[top] = top
				w.imports[full] = full
				w.bind(top, top, top)
			case "aliased_import":
				if nm, al := c.ChildByFieldName("name"), c.ChildByFieldName("alias"); nm != nil && al != nil {
					w.imports[w.text(al)] = w.text(nm)
					w.bind(w.text(al), w.text(nm), w.text(nm))
				}
			}
		}
		return
	case "import_from_statement":
		mod := ""
		if m := n.ChildByFieldName("module_name"); m != nil {
			mod = w.text(m)
		}
		// Bindings keep the relative form (fromTarget); resolved names use
		// the absolute module, so `from .compat import x` in a/b/c.py calls
		// a.b.compat.x and links to that module's function.
		absMod := absModule(w.pkg, mod)
		for _, c := range named(n) {
			if c == nil || (n.ChildByFieldName("module_name") != nil && c.StartByte() == n.ChildByFieldName("module_name").StartByte()) {
				continue
			}
			switch c.Kind() {
			case "dotted_name":
				nm := w.text(c)
				w.imports[nm] = strings.TrimPrefix(absMod+"."+nm, ".")
				w.bind(nm, fromTarget(mod, nm), w.imports[nm])
			case "aliased_import":
				if nm, al := c.ChildByFieldName("name"), c.ChildByFieldName("alias"); nm != nil && al != nil {
					w.imports[w.text(al)] = strings.TrimPrefix(absMod+"."+w.text(nm), ".")
					w.bind(w.text(al), fromTarget(mod, w.text(nm)), w.imports[w.text(al)])
				}
			}
		}
		return
	case "function_definition", "class_definition":
		w.defDepth++
		defer func() { w.defDepth-- }()
	}
	for _, c := range named(n) {
		w.collectImports(c)
	}
}

func (w *walker) bind(name, target, prefix string) {
	w.bindings = append(w.bindings, indexer.ImportBinding{Name: name, Target: target, Prefix: prefix, TopLevel: w.defDepth == 0})
}

// packageOf is the dotted package a file lives in: a/b/c.py and
// a/b/__init__.py are both in a.b.
func packageOf(p string) string {
	d := path.Dir(filepath.ToSlash(p))
	if d == "." || d == "/" {
		return ""
	}
	return strings.ReplaceAll(strings.Trim(d, "/"), "/", ".")
}

// absModule turns a relative module (".compat", "..util.x") into an absolute
// one from the importing file's package. Absolute modules, and relative ones
// that climb above the scanned tree, are returned as written.
func absModule(pkg, mod string) string {
	n := len(mod) - len(strings.TrimLeft(mod, "."))
	if n == 0 {
		return mod
	}
	parts := []string{}
	if pkg != "" {
		parts = strings.Split(pkg, ".")
	}
	if n-1 > len(parts) {
		return mod
	}
	base := parts[:len(parts)-(n-1)]
	if rest := mod[n:]; rest != "" {
		base = append(append([]string{}, base...), rest)
	}
	return strings.Join(base, ".")
}

// fromTarget is the name `from mod import nm` binds, keeping a relative
// module's leading dots: (".compat", "x") is ".compat.x", ("..", "x") "..x".
func fromTarget(mod, nm string) string {
	if strings.Trim(mod, ".") == "" {
		return mod + nm
	}
	return mod + "." + nm
}

// resolve returns the dotted name an expression refers to, using imports and
// tracked local assignments, and whether its base was resolved.
func (w *walker) resolve(n *node) (string, bool) {
	if n == nil {
		return "", false
	}
	switch n.Kind() {
	case "identifier":
		name := w.text(n)
		for i := len(w.fns) - 1; i >= 0; i-- {
			if t, ok := w.fns[i].vars[name]; ok {
				return t, true
			}
		}
		if t, ok := w.imports[name]; ok {
			return t, true
		}
		return name, false
	case "attribute":
		base, ok := w.resolve(n.ChildByFieldName("object"))
		attr := ""
		if a := n.ChildByFieldName("attribute"); a != nil {
			attr = w.text(a)
		}
		// `self.x` resolves to whatever the class assigned to it.
		if !ok && base == "self" && attr != "" {
			if t, found := w.selfAttr(attr); found {
				return t, true
			}
		}
		return base + "." + attr, ok
	case "call":
		return w.resolve(n.ChildByFieldName("function"))
	case "await", "parenthesized_expression":
		if c := n.NamedChild(0); c != nil {
			return w.resolve(c)
		}
	}
	return w.frag(n), false
}

// ctorFacts are the keyword arguments of the call that produced a value, so
// a call through that value can see how it was configured: a client built
// with ChatOpenAI(timeout=30) has a timeout even though .predict() names none.
type ctorFacts struct {
	kwargs []any
	values map[string]any
}

func (w *walker) ctorOf(call *node) ctorFacts {
	a := w.args(call.ChildByFieldName("arguments"))
	return ctorFacts{kwargs: a.kwargs, values: a.kwargValues}
}

// receiverCtor returns how the receiver of a call was constructed, for a
// local variable or a self attribute assigned from exactly one call, and
// where that construction lives: "module" (one object for the whole process,
// shared by every request), "function" (built for this call) or "instance"
// (an attribute on self).
func (w *walker) receiverCtor(obj *node) (ctorFacts, string, bool) {
	if obj == nil {
		return ctorFacts{}, "", false
	}
	switch obj.Kind() {
	case "identifier":
		name := w.text(obj)
		// The innermost scope that binds the name decides, as in Lookup: a
		// parameter or loop variable named `client` hides a module-level
		// `client = OpenAI(...)`, and its construction is not ours to see.
		for i := len(w.fns) - 1; i >= 0; i-- {
			if c, ok := w.fns[i].ctor[name]; ok {
				if w.fns[i].scope != nil && w.fns[i].scope.Has(name) && w.fns[i].scope.Count(name) > 1 {
					return ctorFacts{}, "", false // rebound elsewhere in this scope
				}
				if i == 0 {
					return c, "module", true
				}
				return c, "function", true
			}
			if _, bound := w.fns[i].vars[name]; bound || w.fns[i].scope.Has(name) {
				return ctorFacts{}, "", false
			}
		}
	case "attribute":
		o, at := obj.ChildByFieldName("object"), obj.ChildByFieldName("attribute")
		if o != nil && at != nil && o.Kind() == "identifier" && w.text(o) == "self" && len(w.classes) > 0 {
			if _, ok := w.selfAttr(w.text(at)); ok {
				c, ok := w.selfCtor[w.classKey()][w.text(at)]
				if !ok {
					return ctorFacts{}, "", false
				}
				return c, "instance", true
			}
		}
	}
	return ctorFacts{}, "", false
}

// chainRoot walks `client.chat.completions` back to `client` (or
// `self.client`), the value whose construction configured the call.
func (w *walker) chainRoot(n *node) *node {
	for n != nil && n.Kind() == "attribute" {
		o := n.ChildByFieldName("object")
		if o != nil && o.Kind() == "identifier" {
			if w.text(o) == "self" {
				return n
			}
			return o
		}
		n = o
	}
	return n
}

// classKey names the class being walked, nested classes included.
func (w *walker) classKey() string { return strings.Join(w.classes, ".") }

// selfAttr returns the dotted type assigned to `self.<attr>` in the class
// being walked. Only the innermost class counts: a nested class's self is a
// different object from its enclosing class's.
func (w *walker) selfAttr(attr string) (string, bool) {
	if len(w.classes) == 0 {
		return "", false
	}
	t, ok := w.selfAttrs[w.classKey()][attr]
	return t, ok && t != ""
}

// collectSelfAttrs records `self.x = <call>` for one class, resolving the
// call through imports. An attribute assigned twice from different calls is
// recorded as unknown rather than guessed, the same rule Scope uses for
// literals: a type is reported only when the code can have no other.
func (w *walker) collectSelfAttrs(class *node) {
	key := w.classKey()
	if w.selfAttrs == nil {
		w.selfAttrs = map[string]map[string]string{}
	}
	if _, done := w.selfAttrs[key]; done {
		return
	}
	attrs := map[string]string{}
	ctors := map[string]ctorFacts{}
	var walk func(n *node)
	walk = func(n *node) {
		if n == nil {
			return
		}
		// A nested class has its own self; it is collected on its own visit.
		if n.Kind() == "class_definition" && !sameNode(n, class) {
			return
		}
		if n.Kind() == "assignment" {
			left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if right != nil && right.Kind() == "await" && right.NamedChild(0) != nil {
				right = right.NamedChild(0)
			}
			if left != nil && right != nil && left.Kind() == "attribute" {
				obj := left.ChildByFieldName("object")
				at := left.ChildByFieldName("attribute")
				if obj != nil && at != nil && obj.Kind() == "identifier" && w.text(obj) == "self" {
					name := w.text(at)
					t := ""
					if right.Kind() == "call" {
						if r, ok := w.resolve(right); ok {
							t = r
						}
					}
					if prev, seen := attrs[name]; seen {
						// Assigned more than once: the type stays known only
						// when every assignment agrees, and the construction
						// arguments are no longer one set, so they are dropped.
						if prev != t {
							attrs[name] = ""
						}
						delete(ctors, name)
					} else {
						attrs[name] = t
						if t != "" {
							ctors[name] = w.ctorOf(right)
						}
					}
				}
			}
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(class)
	w.selfAttrs[key] = attrs
	if w.selfCtor == nil {
		w.selfCtor = map[string]map[string]ctorFacts{}
	}
	w.selfCtor[key] = ctors
}

// --- traversal ---

func countErrors(n *node) int {
	c := 0
	if n.IsError() || n.IsMissing() {
		c++
	}
	if !n.HasError() {
		return c
	}
	for _, x := range children(n) {
		c += countErrors(x)
	}
	return c
}

func (w *walker) visit(n *node) {
	switch n.Kind() {
	case "decorated_definition":
		var decs []*node
		for _, c := range named(n) {
			if c.Kind() == "decorator" {
				decs = append(decs, c)
				w.markDecorator(c)
				w.visit(c)
			}
		}
		if def := n.ChildByFieldName("definition"); def != nil {
			if def.Kind() == "function_definition" {
				w.function(def, decs)
			} else {
				w.visit(def)
			}
		}
		return
	case "function_definition":
		w.function(n, nil)
		return
	case "class_definition":
		name := ""
		if nm := n.ChildByFieldName("name"); nm != nil {
			name = w.text(nm)
		}
		w.classes = append(w.classes, name)
		// Collect `self.x = call(...)` across the whole class before any
		// method is walked, so a method defined above __init__ resolves too.
		w.collectSelfAttrs(n)
		for _, c := range named(n) {
			w.visit(c)
		}
		w.classes = w.classes[:len(w.classes)-1]
		return
	case "for_statement", "while_statement":
		w.loop(n)
		// The iterable of a for loop is evaluated once; only the body (and a
		// while condition) runs per iteration.
		for _, c := range named(n) {
			once := n.Kind() == "for_statement" && (sameNode(c, n.ChildByFieldName("left")) || sameNode(c, n.ChildByFieldName("right")))
			if !once {
				w.loopDepth++
			}
			w.visit(c)
			if !once {
				w.loopDepth--
			}
		}
		return
	case "list_comprehension", "set_comprehension", "dictionary_comprehension", "generator_expression":
		// The first iterable is evaluated once; the rest runs per item.
		var first *node
		for _, c := range named(n) {
			if c.Kind() == "for_in_clause" {
				first = c.ChildByFieldName("right")
				break
			}
		}
		if first != nil {
			w.visit(first)
		}
		w.loopDepth++
		w.compDepth++
		var walkRest func(*node)
		walkRest = func(x *node) {
			for _, c := range named(x) {
				if sameNode(c, first) {
					continue
				}
				if c.Kind() == "for_in_clause" {
					walkRest(c)
					continue
				}
				w.visit(c)
			}
		}
		walkRest(n)
		w.compDepth--
		w.loopDepth--
		return
	case "try_statement":
		for _, c := range named(n) {
			switch c.Kind() {
			case "block":
				w.tryDepth++
				w.visit(c)
				w.tryDepth--
			case "except_clause", "except_group_clause":
				w.except(c, n)
				w.excDepth++
				for _, cc := range named(c) {
					w.visit(cc)
				}
				w.excDepth--
			default:
				w.visit(c)
			}
		}
		return
	case "with_statement":
		w.withItems(n)
	case "assignment":
		w.assignment(n)
	case "if_statement":
		w.ifNone(n)
		if c := n.ChildByFieldName("condition"); c != nil && isMainGuard(w.text(c)) {
			w.hasMain = true
		}
	case "call":
		w.call(n)
	case "string", "concatenated_string":
		w.sqlString(n)
	}
	for _, c := range named(n) {
		w.visit(c)
	}
}

func isMainGuard(cond string) bool {
	c := strings.ReplaceAll(collapse(cond), "'", "\"")
	return c == `__name__ == "__main__"` || c == `"__main__" == __name__`
}

func (w *walker) markDecorator(dec *node) {
	for _, c := range named(dec) {
		if c.Kind() == "call" {
			if w.decCalls == nil {
				w.decCalls = map[uint]bool{}
			}
			w.decCalls[c.StartByte()] = true
		}
	}
}

// --- functions ---

var routeVerbs = map[string]string{
	"get": "GET", "post": "POST", "put": "PUT", "patch": "PATCH", "delete": "DELETE",
	"head": "HEAD", "options": "OPTIONS", "route": "ANY", "api_route": "ANY", "websocket": "WEBSOCKET",
}

func (w *walker) function(n *node, decs []*node) {
	name := ""
	if nm := n.ChildByFieldName("name"); nm != nil {
		name = w.text(nm)
	}
	async := false
	for _, c := range children(n) {
		if c.Kind() == "async" {
			async = true
		}
	}
	parts := append([]string{}, w.classes...)
	if outer := w.fn().qual; outer != "" {
		parts = []string{outer}
	}
	qual := strings.Join(append(parts, name), ".")

	var decFacts []any
	var route map[string]any
	for _, d := range decs {
		expr := d.NamedChild(0)
		if expr == nil {
			continue
		}
		df := map[string]any{"kwargs": []any{}, "kwarg": map[string]any{}, "nargs": int64(0), "kwargs_splat": false}
		target := expr
		if expr.Kind() == "call" {
			target = expr.ChildByFieldName("function")
			a := w.args(expr.ChildByFieldName("arguments"))
			df["kwargs"], df["kwarg"], df["nargs"] = a.kwargs, a.kwarg, a.nargs
			// @retry(**config): settings we cannot see.
			df["kwargs_splat"] = a.kwSplat
			if target != nil && target.Kind() == "attribute" {
				verb := w.text(target.ChildByFieldName("attribute"))
				if m, ok := routeVerbs[verb]; ok && strings.HasPrefix(a.firstString, "/") {
					route = map[string]any{"method": m, "path": a.firstString}
				}
			}
		}
		res, _ := w.resolve(target)
		df["name"] = res
		decFacts = append(decFacts, df)
	}
	var params []any
	mutableDefaults := []any{}
	if ps := n.ChildByFieldName("parameters"); ps != nil {
		for _, p := range named(ps) {
			id := p
			if p.Kind() != "identifier" {
				if c := p.ChildByFieldName("name"); c != nil {
					id = c
				} else if c := p.NamedChild(0); c != nil {
					id = c
				}
			}
			params = append(params, w.text(id))
			// def f(items=[]): one list shared by every call.
			if v := p.ChildByFieldName("value"); v != nil && isMutableLiteral(w, v) {
				mutableDefaults = append(mutableDefaults, w.text(id))
			}
		}
	}

	ctx := &fnCtx{name: name, qual: qual, async: async, route: route != nil,
		vars: map[string]string{}, assigned: map[string]map[string]any{}}
	body := n.ChildByFieldName("body")
	ctx.scope = w.scanScope(body, params)
	w.fns = append(w.fns, ctx)
	if body != nil {
		sum := w.summarize(body)
		ctx.calls, ctx.strings, ctx.names = sum.calls, sum.strings, sum.names
		ctx.callArgs = sum.callArgs
	}
	ex := w.exits(body)
	facts := map[string]any{
		"name": name, "qualname": qual, "async": async, "is_method": len(w.classes) > 0,
		// nested: defined inside another function, so it (and any cache on it)
		// lives only as long as that call.
		"nested":     len(w.fns) > 2,
		"decorators": orEmpty(decFacts), "params": orEmpty(params), "calls": orEmpty(ctx.calls),
		"call_args": orEmpty(ctx.callArgs),
		// names and strings: identifiers and string literals in the body, as
		// loops already carry them (fn_names / fn_strings).
		"names": orEmpty(ctx.names), "strings": orEmpty(ctx.strings),
		// mutable_defaults: parameters whose default is a list, dict or set
		// literal (or list(), dict(), set()), created once and shared.
		"mutable_defaults": mutableDefaults,
		"exits":            orEmpty(ex.Exits), "finally": orEmpty(ex.Finally),
	}
	if route != nil {
		facts["route"] = route
	}
	w.add(indexer.SiteFunction, n, facts)
	saved := [4]int{w.loopDepth, w.compDepth, w.tryDepth, w.excDepth}
	w.loopDepth, w.compDepth, w.tryDepth, w.excDepth = 0, 0, 0, 0
	if body != nil {
		w.visit(body)
	}
	w.loopDepth, w.compDepth, w.tryDepth, w.excDepth = saved[0], saved[1], saved[2], saved[3]
	w.fns = w.fns[:len(w.fns)-1]
}

func orEmpty(l []any) []any {
	if l == nil {
		return []any{}
	}
	return l
}

// --- calls ---

type argFacts struct {
	kwargs              []any
	kwarg               map[string]any
	nargs               int64
	kwSplat, argSplat   bool
	firstString         string
	firstStringIsString bool
	anyString           string // first string literal among the positionals
	anyStringFound      bool
	args                []any          // positional argument texts
	argValues           map[string]any // position -> literal value
	kwargValues         map[string]any // keyword -> literal value
	argVars, kwargVars  map[string]any // position or keyword -> variable whose literal value was used
}

func (w *walker) args(al *node) argFacts {
	a := argFacts{kwargs: []any{}, kwarg: map[string]any{}, args: []any{}, argValues: map[string]any{}, kwargValues: map[string]any{},
		argVars: map[string]any{}, kwargVars: map[string]any{}}
	if al == nil {
		return a
	}
	first := true
	for _, c := range named(al) {
		switch c.Kind() {
		case "keyword_argument":
			k := w.text(c.ChildByFieldName("name"))
			a.kwargs = append(a.kwargs, k)
			if v := c.ChildByFieldName("value"); v != nil {
				a.kwarg[k] = w.frag(v)
				if lit, ok := w.literal(v); ok {
					a.kwargValues[k] = lit
				} else if lit, ok := w.constValue(v); ok {
					a.kwargValues[k] = lit
					a.kwargVars[k] = w.text(v)
				}
			}
		case "dictionary_splat":
			a.kwSplat = true
		case "list_splat":
			a.argSplat = true
		case "comment":
		default:
			if lit, ok := w.literal(c); ok {
				a.argValues[strconv.FormatInt(a.nargs, 10)] = lit
			} else if lit, ok := w.constValue(c); ok {
				a.argValues[strconv.FormatInt(a.nargs, 10)] = lit
				a.argVars[strconv.FormatInt(a.nargs, 10)] = w.text(c)
			}
			a.args = append(a.args, w.frag(c))
			a.nargs++
			s, ok := w.stringValue(c)
			if first && ok {
				a.firstString, a.firstStringIsString = s, true
			}
			if ok && !a.anyStringFound {
				a.anyString, a.anyStringFound = s, true
			}
			first = false
		}
	}
	return a
}

// stringValue returns the content of a string literal (interpolations shown
// as {}), or of implicitly concatenated literals.
func (w *walker) stringValue(n *node) (string, bool) {
	switch n.Kind() {
	case "string":
		var b strings.Builder
		for _, c := range named(n) {
			switch c.Kind() {
			case "string_content", "escape_sequence":
				b.WriteString(w.text(c))
			case "interpolation":
				b.WriteString("{}")
			}
		}
		return indexer.Truncate(b.String(), maxString), true
	case "concatenated_string":
		var parts []string
		for _, c := range named(n) {
			if s, ok := w.stringValue(c); ok {
				parts = append(parts, s)
			}
		}
		return indexer.Truncate(strings.Join(parts, ""), maxString), true
	}
	return "", false
}

// literal returns the value of a literal expression: a number, a string
// without interpolation, or a boolean.
// sharedState finds module-level and class-level mutable state, and records
// a shared_write site for every write to it from inside a function, noting
// whether the write is under a lock (`with lock:`, or between acquire and
// release on the same lock).
func (w *walker) sharedState(root *node) []any {
	state := []any{}
	module := map[string]string{} // name -> kind
	counters := map[string]bool{}
	classAttrs := map[string]map[string]string{} // class -> attr -> kind
	for _, st := range named(root) {
		if st.Kind() != "expression_statement" {
			continue
		}
		a := st.NamedChild(0)
		if a == nil || a.Kind() != "assignment" {
			continue
		}
		l, r := a.ChildByFieldName("left"), a.ChildByFieldName("right")
		if l == nil || r == nil || l.Kind() != "identifier" {
			continue
		}
		name := w.text(l)
		kind := pyContainerKind(r, w.text(r))
		if kind == "" {
			if r.Kind() == "integer" || r.Kind() == "float" {
				kind, counters[name] = "counter", true
			} else {
				continue
			}
		}
		if kind != "counter" {
			module[name] = kind
		}
		state = append(state, map[string]any{"name": name, "kind": kind, "scope": "module", "line": int64(line(l))})
	}
	var classes func(n *node)
	classes = func(n *node) {
		if n.Kind() == "class_definition" {
			cname := w.text(n.ChildByFieldName("name"))
			if body := n.ChildByFieldName("body"); body != nil {
				for _, st := range named(body) {
					if st.Kind() != "expression_statement" || st.NamedChild(0) == nil || st.NamedChild(0).Kind() != "assignment" {
						continue
					}
					a := st.NamedChild(0)
					l, r := a.ChildByFieldName("left"), a.ChildByFieldName("right")
					if l == nil || r == nil || l.Kind() != "identifier" {
						continue
					}
					if kind := pyContainerKind(r, w.text(r)); kind != "" {
						if classAttrs[cname] == nil {
							classAttrs[cname] = map[string]string{}
						}
						classAttrs[cname][w.text(l)] = kind
						state = append(state, map[string]any{"name": cname + "." + w.text(l), "kind": kind, "scope": "class", "line": int64(line(l))})
					}
				}
			}
		}
		for _, c := range named(n) {
			classes(c)
		}
	}
	classes(root)
	if len(module) == 0 && len(counters) == 0 && len(classAttrs) == 0 {
		return state
	}
	// Walk every function with its class, its global names and its locks.
	var fn func(n *node, class string)
	fn = func(n *node, class string) {
		switch n.Kind() {
		case "class_definition":
			cname := w.text(n.ChildByFieldName("name"))
			for _, c := range named(n) {
				fn(c, cname)
			}
			return
		case "function_definition":
			w.sharedWrites(n, class, module, counters, classAttrs[class])
			return // nested functions are visited by sharedWrites
		}
		for _, c := range named(n) {
			fn(c, class)
		}
	}
	fn(root, "")
	return state
}

func pyContainerKind(r *node, text string) string {
	switch r.Kind() {
	case "dictionary", "dictionary_comprehension":
		return "map"
	case "list", "list_comprehension":
		return "list"
	case "set", "set_comprehension":
		return "set"
	case "call":
		return indexer.MutableKind(text)
	}
	return ""
}

func (w *walker) sharedWrites(fnNode *node, class string, module map[string]string, counters map[string]bool, attrs map[string]string) {
	body := fnNode.ChildByFieldName("body")
	if body == nil {
		return
	}
	globals := map[string]bool{}
	locals := map[string]bool{}
	if ps := fnNode.ChildByFieldName("parameters"); ps != nil {
		for _, p := range named(ps) {
			id := p
			if c := p.ChildByFieldName("name"); c != nil {
				id = c
			} else if p.Kind() != "identifier" && p.NamedChild(0) != nil {
				id = p.NamedChild(0)
			}
			locals[w.text(id)] = true
		}
	}
	// Lock regions: with-blocks on lock-like expressions, and acquire ...
	// release pairs on one receiver.
	type span struct{ a, b int }
	var locked []span
	acquired := map[string]int{}
	var scan func(n *node)
	scan = func(n *node) {
		switch n.Kind() {
		case "function_definition", "lambda", "class_definition":
			if n != fnNode {
				if n.Kind() == "function_definition" {
					w.sharedWrites(n, class, module, counters, attrs)
				}
				return
			}
		case "global_statement":
			for _, c := range named(n) {
				globals[w.text(c)] = true
			}
		case "with_statement":
			for _, c := range named(n) {
				if c.Kind() == "with_clause" && indexer.LockText.MatchString(w.text(c)) {
					locked = append(locked, span{line(n), int(n.EndRow()) + 1})
				}
			}
		case "call":
			if f := n.ChildByFieldName("function"); f != nil && f.Kind() == "attribute" {
				recv, meth := w.text(f.ChildByFieldName("object")), w.text(f.ChildByFieldName("attribute"))
				switch meth {
				case "acquire":
					acquired[recv] = line(n)
				case "release":
					if a, ok := acquired[recv]; ok {
						locked = append(locked, span{a, line(n)})
						delete(acquired, recv)
					}
				}
			}
		case "assignment", "augmented_assignment":
			if l := n.ChildByFieldName("left"); l != nil && l.Kind() == "identifier" && n.Kind() == "assignment" && !globals[w.text(l)] {
				locals[w.text(l)] = true
			}
		}
		for _, c := range named(n) {
			scan(c)
		}
	}
	scan(body)
	for recv, a := range acquired {
		_ = recv
		locked = append(locked, span{a, int(fnNode.EndRow()) + 1})
	}
	under := func(l int) bool {
		for _, s := range locked {
			if l >= s.a && l <= s.b {
				return true
			}
		}
		return false
	}
	target := func(x *node) (name, scope string, ok bool) {
		switch x.Kind() {
		case "identifier":
			n := w.text(x)
			if _, ok := module[n]; ok && !locals[n] {
				return n, "module", true
			}
		case "attribute":
			obj, attr := x.ChildByFieldName("object"), w.text(x.ChildByFieldName("attribute"))
			if obj != nil && (w.text(obj) == "self" || w.text(obj) == "cls" || w.text(obj) == class) {
				if _, ok := attrs[attr]; ok {
					return class + "." + attr, "class", true
				}
			}
		}
		return "", "", false
	}
	add := func(at *node, name, scope, op string) {
		w.sites = append(w.sites, indexer.Site{Kind: indexer.SiteSharedWrite, Line: line(at), EndLine: int(at.EndRow()) + 1,
			Col: int(at.Col()) + 1, Symbol: "", Facts: map[string]any{"var": name, "scope": scope, "op": op, "under_lock": under(line(at))}})
	}
	var walk func(n *node)
	walk = func(n *node) {
		switch n.Kind() {
		case "function_definition", "lambda", "class_definition":
			if n != fnNode {
				return
			}
		case "assignment", "augmented_assignment":
			l := n.ChildByFieldName("left")
			op := "assign"
			if n.Kind() == "augmented_assignment" {
				op = "augmented"
			}
			switch {
			case l == nil:
			case l.Kind() == "subscript":
				if name, scope, ok := target(l.ChildByFieldName("value")); ok {
					add(n, name, scope, "subscript")
				}
			case l.Kind() == "identifier" && globals[w.text(l)] && (module[w.text(l)] != "" || counters[w.text(l)]):
				add(n, w.text(l), "module", op)
			case l.Kind() == "attribute" && op == "augmented":
				if name, scope, ok := target(l); ok {
					add(n, name, scope, op)
				}
			}
		case "delete_statement":
			for _, c := range named(n) {
				if c.Kind() == "subscript" {
					if name, scope, ok := target(c.ChildByFieldName("value")); ok {
						add(n, name, scope, "delete")
					}
				}
			}
		case "call":
			if f := n.ChildByFieldName("function"); f != nil && f.Kind() == "attribute" {
				if meth := w.text(f.ChildByFieldName("attribute")); indexer.MutatingMethod.MatchString(meth) {
					if name, scope, ok := target(f.ChildByFieldName("object")); ok {
						add(n, name, scope, "method")
					}
				}
			}
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
}

// assignedTo returns the variable a call's result is stored in:
// `f = open(p)` and `conn = await pool.acquire()` give f and conn.
func (w *walker) assignedTo(call *node) string {
	cur := call
	p := cur.Parent()
	if p != nil && p.Kind() == "await" {
		cur, p = p, p.Parent()
	}
	if p == nil || p.Kind() != "assignment" || !sameNode(p.ChildByFieldName("right"), cur) {
		return ""
	}
	if l := p.ChildByFieldName("left"); l != nil && (l.Kind() == "identifier" || l.Kind() == "attribute") {
		return w.text(l)
	}
	return ""
}

// exits lists a function body's returns and raises, and its finally
// blocks, without entering nested functions.
func (w *walker) exits(body *node) indexer.ExitFacts {
	var e indexer.ExitFacts
	if body == nil {
		return e
	}
	var walk func(n *node)
	walk = func(n *node) {
		switch n.Kind() {
		case "function_definition", "lambda", "class_definition":
			return
		case "return_statement":
			e.Exit(line(n), "return")
		case "raise_statement":
			e.Exit(line(n), "raise")
		case "finally_clause":
			e.FinallyBlock(line(n), int(n.EndRow())+1)
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return e
}

// constValue resolves a variable to the literal it was assigned, when it is
// assigned exactly once in the innermost scope that binds it.
func (w *walker) constValue(n *node) (any, bool) {
	if n == nil || n.Kind() != "identifier" {
		return nil, false
	}
	scopes := make([]*indexer.Scope, 0, len(w.fns))
	for _, f := range w.fns {
		scopes = append(scopes, f.scope)
	}
	return indexer.Lookup(scopes, w.text(n))
}

// scanScope records the names a function body or module binds, and the
// literal value of those assigned once. Nested functions and classes have
// their own scopes.
func (w *walker) scanScope(body *node, params []any) *indexer.Scope {
	s := indexer.NewScope()
	for _, p := range params {
		if ps, ok := p.(string); ok {
			s.Bind(strings.TrimLeft(ps, "*"))
		}
	}
	if body == nil {
		return s
	}
	var targets func(t *node)
	targets = func(t *node) {
		switch t.Kind() {
		case "identifier":
			s.Bind(w.text(t))
		case "pattern_list", "tuple_pattern", "list_pattern", "expression_list", "tuple", "list", "list_splat_pattern", "as_pattern_target", "parenthesized_expression":
			for _, c := range named(t) {
				targets(c)
			}
		}
	}
	var walk func(n *node)
	walk = func(n *node) {
		switch n.Kind() {
		case "function_definition", "class_definition", "lambda":
			if nm := n.ChildByFieldName("name"); nm != nil {
				s.Bind(w.text(nm))
			}
			// A nested function can rebind this scope's names through
			// global or nonlocal: those names are never constant.
			var rebinds func(m *node)
			rebinds = func(m *node) {
				if m.Kind() == "global_statement" || m.Kind() == "nonlocal_statement" {
					for _, c := range named(m) {
						s.Bind(w.text(c))
						s.Bind(w.text(c))
					}
				}
				for _, c := range named(m) {
					rebinds(c)
				}
			}
			rebinds(n)
			return
		case "assignment":
			l, r := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if l != nil && l.Kind() == "identifier" {
				if v, ok := w.literalOrNil(r); ok {
					s.BindLiteral(w.text(l), v)
				} else {
					s.Bind(w.text(l))
				}
			} else if l != nil {
				targets(l)
			}
		case "augmented_assignment", "named_expression":
			if l := n.ChildByFieldName("left"); l != nil {
				targets(l)
			} else if nm := n.ChildByFieldName("name"); nm != nil {
				s.Bind(w.text(nm))
			}
		case "for_statement", "for_in_clause":
			if l := n.ChildByFieldName("left"); l != nil {
				targets(l)
			}
		case "as_pattern", "with_item":
			if a := n.ChildByFieldName("alias"); a != nil {
				targets(a)
			}
		case "global_statement", "nonlocal_statement":
			for _, c := range named(n) {
				s.Bind(w.text(c))
				s.Bind(w.text(c)) // shared with another scope: never a constant here
			}
		case "import_statement", "import_from_statement":
			for _, c := range named(n) {
				if c.Kind() == "aliased_import" {
					if a := c.ChildByFieldName("alias"); a != nil {
						s.Bind(w.text(a))
					}
				} else if c.Kind() == "dotted_name" {
					s.Bind(strings.SplitN(w.text(c), ".", 2)[0])
				}
			}
		case "except_clause":
			for _, c := range named(n) {
				if c.Kind() == "as_pattern" {
					if a := c.ChildByFieldName("alias"); a != nil {
						targets(a)
					}
				}
			}
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return s
}

func (w *walker) literalOrNil(n *node) (any, bool) {
	if n == nil {
		return nil, false
	}
	return w.literal(n)
}

func (w *walker) literal(n *node) (any, bool) {
	switch n.Kind() {
	case "integer", "float":
		return indexer.ParseNumber(w.text(n))
	case "true":
		return true, true
	case "false":
		return false, true
	case "unary_operator":
		if op := n.ChildByFieldName("operator"); op != nil && w.text(op) == "-" {
			if v, ok := w.literal(n.ChildByFieldName("argument")); ok {
				switch x := v.(type) {
				case int64:
					return -x, true
				case float64:
					return -x, true
				}
			}
		}
	case "string", "concatenated_string":
		var interp func(*node) bool
		interp = func(m *node) bool {
			if m.Kind() == "interpolation" {
				return true
			}
			for _, c := range named(m) {
				if interp(c) {
					return true
				}
			}
			return false
		}
		if interp(n) {
			return nil, false
		}
		return w.stringValue(n)
	}
	return nil, false
}

var pyRegexCall = regexp.MustCompile(`^(re|regex)\.(compile|match|search|fullmatch|sub|subn|findall|finditer|split)$`)

func (w *walker) callInfo(n *node) map[string]any {
	fnode := n.ChildByFieldName("function")
	callee, ok := w.resolve(fnode)
	name, receiver, rtype := callee, "", ""
	if fnode != nil && fnode.Kind() == "attribute" {
		name = w.text(fnode.ChildByFieldName("attribute"))
		obj := fnode.ChildByFieldName("object")
		receiver = w.frag(obj)
		if t, rok := w.resolve(obj); rok {
			rtype = t
		}
	} else if fnode != nil && fnode.Kind() == "identifier" {
		name = w.text(fnode)
	}
	return map[string]any{"callee": callee, "resolved": ok, "name": name, "receiver": receiver, "receiver_type": rtype}
}

func (w *walker) call(n *node) {
	f := w.callInfo(n)
	a := w.args(n.ChildByFieldName("arguments"))
	parent := n.Parent()
	awaited := parent != nil && parent.Kind() == "await"
	stmt := parent
	if awaited {
		stmt = parent.Parent()
	}
	discarded := stmt != nil && stmt.Kind() == "expression_statement"
	fc := w.fn()
	f["kwargs"], f["kwarg"], f["nargs"] = a.kwargs, a.kwarg, a.nargs
	f["args"], f["arg_values"], f["kwarg_values"] = a.args, a.argValues, a.kwargValues
	f["arg_vars"], f["kwarg_vars"] = a.argVars, a.kwargVars
	f["has_kwargs_splat"], f["has_args_splat"] = a.kwSplat, a.argSplat
	f["first_string"] = a.firstString
	f["sql_verb"] = ""
	if a.firstStringIsString {
		f["sql_verb"] = sqlVerb(a.firstString)
	}
	f["awaited"], f["discarded"] = awaited, discarded
	f["chain"] = w.chain(n)
	f["is_decorator"] = w.decCalls[n.StartByte()]
	f["context_manager"] = w.withCalls[n.StartByte()]
	f["in_async"] = fc.async
	f["loop_depth"] = int64(w.loopDepth)
	f["in_comprehension"] = w.compDepth > 0
	f["in_format"] = w.inFormat(n)
	f["in_try"] = w.tryDepth > 0
	f["in_except"] = w.excDepth > 0
	f["in_function"] = len(w.fns) > 1
	f["in_route"] = fc.route
	f["function"] = fc.name
	f["assigned_to"] = w.assignedTo(n)
	// receiver_ctor_known says the call that built the receiver was seen, so
	// a missing setting (timeout, retries) is a fact rather than a guess; a
	// client passed in as a parameter is configured somewhere we cannot see.
	// receiver_scope says where that construction lives: a "module" object is
	// one instance shared by every request the process serves.
	f["receiver_kwargs"], f["receiver_kwarg_values"], f["receiver_ctor_known"] = []any{}, map[string]any{}, false
	f["receiver_scope"] = ""
	if fn := n.ChildByFieldName("function"); fn != nil && fn.Kind() == "attribute" {
		obj := fn.ChildByFieldName("object")
		if c, scope, ok := w.receiverCtor(w.chainRoot(obj)); ok {
			f["receiver_kwargs"], f["receiver_kwarg_values"], f["receiver_ctor_known"] = c.kwargs, c.values, true
			f["receiver_scope"] = scope
		}
	}
	w.add(indexer.SiteCall, n, f)
	if callee, _ := f["callee"].(string); pyRegexCall.MatchString(callee) && a.firstStringIsString {
		w.add(indexer.SiteRegex, n, indexer.RegexFacts(a.firstString, indexer.RegexBacktracking, callee, map[string]any{
			"function": fc.name, "in_async": fc.async, "in_function": len(w.fns) > 1, "in_route": fc.route,
			"loop_depth": int64(w.loopDepth),
		}))
	}
	if lvl := logLevel(f); lvl != "" && a.anyStringFound {
		w.add(indexer.SiteLog, n, map[string]any{
			"level": lvl, "template": a.anyString, "logger": f["receiver"], "function": fc.name,
			"in_except": w.excDepth > 0,
		})
	}
}

var logLevels = map[string]string{"debug": "debug", "info": "info", "warning": "warning", "warn": "warning",
	"error": "error", "exception": "error", "critical": "critical", "fatal": "critical", "log": "log"}

var loggerName = regexp.MustCompile(`(?i)(^|[._])(log|logger|logging|_log|_logger|structlog)$`)

// logLevel reports the level of a logging call, or "" if it is not one.
func logLevel(f map[string]any) string {
	name, _ := f["name"].(string)
	lvl, ok := logLevels[name]
	if !ok {
		return ""
	}
	callee, _ := f["callee"].(string)
	rtype, _ := f["receiver_type"].(string)
	recv, _ := f["receiver"].(string)
	if strings.HasPrefix(callee, "logging.") || strings.HasPrefix(rtype, "logging.") || strings.HasPrefix(rtype, "structlog.") ||
		strings.HasPrefix(callee, "structlog.") || loggerName.MatchString(recv) {
		return lvl
	}
	return ""
}

// chain lists the methods called on a call's result, in order:
// `Model.objects.filter(x).update(y)` gives ["update"] for the filter call.
func (w *walker) chain(n *node) []any {
	out := []any{}
	cur := n
	for len(out) < 10 {
		attr := cur.Parent()
		if attr == nil || attr.Kind() != "attribute" || !sameNode(attr.ChildByFieldName("object"), cur) {
			break
		}
		call := attr.Parent()
		if call == nil || call.Kind() != "call" || !sameNode(call.ChildByFieldName("function"), attr) {
			break
		}
		out = append(out, w.text(attr.ChildByFieldName("attribute")))
		cur = call
	}
	return out
}

// --- with / assignment tracking ---

func (w *walker) withItems(n *node) {
	var walk func(*node)
	walk = func(x *node) {
		switch x.Kind() {
		case "with_item":
			v := x.ChildByFieldName("value")
			if v == nil {
				return
			}
			call, alias := v, (*node)(nil)
			if v.Kind() == "as_pattern" {
				call = v.NamedChild(0)
				if t := v.ChildByFieldName("alias"); t != nil && t.NamedChild(0) != nil {
					alias = t.NamedChild(0)
				}
			}
			if call != nil && call.Kind() == "await" && call.NamedChild(0) != nil {
				call = call.NamedChild(0)
			}
			if call != nil && call.Kind() == "call" {
				if w.withCalls == nil {
					w.withCalls = map[uint]bool{}
				}
				w.withCalls[call.StartByte()] = true
				if alias != nil && alias.Kind() == "identifier" {
					t, _ := w.resolve(call)
					w.fn().vars[w.text(alias)] = t
				}
			}
			return
		case "block":
			return
		}
		for _, c := range named(x) {
			walk(c)
		}
	}
	walk(n)
}

func (w *walker) assignment(n *node) {
	left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
	if left == nil || right == nil || left.Kind() != "identifier" {
		return
	}
	awaited := false
	if right.Kind() == "await" && right.NamedChild(0) != nil {
		right, awaited = right.NamedChild(0), true
	}
	name := w.text(left)
	fc := w.fn()
	if fc.ctor == nil {
		fc.ctor = map[string]ctorFacts{}
	}
	if right.Kind() != "call" {
		delete(fc.vars, name)
		delete(fc.assigned, name)
		delete(fc.ctor, name)
		return
	}
	t, _ := w.resolve(right)
	fc.ctor[name] = w.ctorOf(right)
	w.fn().vars[name] = t
	info := w.callInfo(right)
	info["awaited"] = awaited
	info["line"] = int64(line(right))
	w.fn().assigned[name] = info
}

// --- missing-value branches ---

func (w *walker) ifNone(n *node) {
	cond := n.ChildByFieldName("condition")
	if cond == nil {
		return
	}
	v := w.noneTestedVar(cond)
	if v == "" {
		return
	}
	src, ok := w.fn().assigned[v]
	if !ok {
		return
	}
	cons := n.ChildByFieldName("consequence")
	var bodyCalls []any
	if cons != nil {
		for _, c := range w.callNodes(cons) {
			info := w.callInfo(c)
			bodyCalls = append(bodyCalls, map[string]any{"callee": info["callee"], "name": info["name"], "receiver": info["receiver"]})
		}
	}
	w.add(indexer.SiteIfNone, n, map[string]any{
		"var": v, "source": src, "body_calls": orEmpty(bodyCalls),
		"function_calls": orEmpty(w.fn().calls), "in_async": w.fn().async, "loop_depth": int64(w.loopDepth),
	})
}

// noneTestedVar returns x for `x is None`, `not x`, `x == None` and the same
// inside `or`.
func (w *walker) noneTestedVar(c *node) string {
	switch c.Kind() {
	case "parenthesized_expression":
		if x := c.NamedChild(0); x != nil {
			return w.noneTestedVar(x)
		}
	case "not_operator":
		if a := c.ChildByFieldName("argument"); a != nil && a.Kind() == "identifier" {
			return w.text(a)
		}
	case "comparison_operator":
		ns := named(c)
		if len(ns) == 2 && ns[0].Kind() == "identifier" && ns[1].Kind() == "none" {
			op := collapse(w.text(c)[len(w.text(ns[0])):int(ns[1].StartByte()-c.StartByte())])
			if op == "is" || op == "==" {
				return w.text(ns[0])
			}
		}
	case "boolean_operator":
		if strings.Contains(w.text(c), " or ") {
			if l := c.ChildByFieldName("left"); l != nil {
				if v := w.noneTestedVar(l); v != "" {
					return v
				}
			}
			if r := c.ChildByFieldName("right"); r != nil {
				return w.noneTestedVar(r)
			}
		}
	}
	return ""
}

// --- SQL strings ---

var sqlStart = regexp.MustCompile(`(?is)^\s*(select\s.+\sfrom\s|insert\s+into\s|update\s+\S+\s+set\s|delete\s+from\s|with\s+\S+\s+as\s*\()`)

func sqlVerb(s string) string {
	if m := sqlStart.FindStringSubmatch(s); m != nil {
		return strings.ToUpper(strings.Fields(m[1])[0])
	}
	return ""
}

// inCollection reports whether a string is an element of a list, set or
// dict literal (a table of examples or prompts) rather than a query assigned
// to a name or passed to a call.
func inCollection(n *node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case "list", "set", "dictionary", "pair":
			return true
		case "concatenated_string", "parenthesized_expression":
			continue
		default:
			return false
		}
	}
	return false
}

func (w *walker) sqlString(n *node) {
	if p := n.Parent(); p != nil && p.Kind() == "concatenated_string" {
		return
	}
	s, _ := w.stringValue(n)
	verb := sqlVerb(s)
	if verb == "" {
		return
	}
	facts := map[string]any{"text": collapse(s), "verb": verb, "loop_depth": int64(w.loopDepth), "in_call": "", "in_collection": inCollection(n)}
	if p := n.Parent(); p != nil && p.Kind() == "argument_list" && p.Parent() != nil && p.Parent().Kind() == "call" {
		c, _ := w.resolve(p.Parent().ChildByFieldName("function"))
		facts["in_call"] = c
	}
	w.add(indexer.SiteSQL, n, facts)
}

// --- subtree summaries for loops and handlers ---

type summary struct {
	calls                                      []any
	callArgs                                   []any // {callee, kwarg_values} for calls passing literal keyword values
	strings                                    []any
	names                                      []any
	hasBreak, hasContinue, hasReturn, hasRaise bool
	returnKinds                                []any
	comments                                   []any
}

// summarize collects facts from a subtree without descending into nested
// function or class definitions.
func (w *walker) summarize(n *node) summary {
	var s summary
	seenNames := map[string]bool{}
	var walk func(*node)
	walk = func(x *node) {
		switch x.Kind() {
		case "function_definition", "class_definition", "lambda":
			return
		case "call":
			c, _ := w.resolve(x.ChildByFieldName("function"))
			if len(s.calls) < maxList {
				s.calls = append(s.calls, c)
			}
			if a := w.args(x.ChildByFieldName("arguments")); len(a.kwargValues) > 0 && len(s.callArgs) < maxList {
				s.callArgs = append(s.callArgs, map[string]any{"callee": c, "kwarg_values": a.kwargValues})
			}
		case "string":
			if v, ok := w.stringValue(x); ok && len(s.strings) < maxList {
				s.strings = append(s.strings, strings.ToLower(indexer.Truncate(v, maxFrag)))
			}
		case "identifier":
			if t := w.text(x); !seenNames[t] && len(s.names) < maxList {
				seenNames[t] = true
				s.names = append(s.names, t)
			}
		case "comment":
			if len(s.comments) < maxList {
				s.comments = append(s.comments, strings.ToLower(indexer.Truncate(w.text(x), maxFrag)))
			}
		case "break_statement":
			s.hasBreak = true
		case "continue_statement":
			s.hasContinue = true
		case "raise_statement":
			s.hasRaise = true
		case "return_statement":
			s.hasReturn = true
			s.returnKinds = append(s.returnKinds, returnKind(x))
		}
		for _, c := range children(x) {
			walk(c)
		}
	}
	walk(n)
	return s
}

func returnKind(r *node) string {
	v := r.NamedChild(0)
	if v == nil {
		return "bare"
	}
	switch v.Kind() {
	case "none":
		return "none"
	case "true", "false":
		return v.Kind()
	case "integer", "float":
		return "number"
	case "string":
		return "string"
	case "list", "dictionary", "tuple", "set":
		if v.NamedChildCount() == 0 {
			return "empty_" + v.Kind()
		}
		return v.Kind()
	}
	return "other"
}

func (w *walker) callNodes(n *node) []*node {
	var out []*node
	var walk func(*node)
	walk = func(x *node) {
		switch x.Kind() {
		case "function_definition", "class_definition", "lambda":
			return
		case "call":
			out = append(out, x)
		}
		for _, c := range named(x) {
			walk(c)
		}
	}
	walk(n)
	return out
}

func (w *walker) exceptTypes(c *node) (types []any, alias string) {
	v := c.ChildByFieldName("value")
	if v == nil {
		for _, x := range named(c) {
			if x.Kind() != "block" && x.Kind() != "comment" {
				v = x
				break
			}
		}
	}
	if v == nil {
		return []any{}, ""
	}
	if v.Kind() == "as_pattern" {
		if t := v.ChildByFieldName("alias"); t != nil {
			alias = w.text(t)
		}
		v = v.NamedChild(0)
	}
	if v == nil {
		return []any{}, alias
	}
	if v.Kind() == "tuple" || v.Kind() == "parenthesized_expression" {
		for _, x := range named(v) {
			r, _ := w.resolve(x)
			types = append(types, r)
		}
		return orEmpty(types), alias
	}
	r, _ := w.resolve(v)
	return []any{r}, alias
}

func isBroad(types []any) bool {
	if len(types) == 0 {
		return true
	}
	for _, t := range types {
		s := t.(string)
		last := s[strings.LastIndex(s, ".")+1:]
		if last == "Exception" || last == "BaseException" {
			return true
		}
	}
	return false
}

func (w *walker) handlerFacts(c *node) map[string]any {
	types, alias := w.exceptTypes(c)
	var body *node
	for _, x := range named(c) {
		if x.Kind() == "block" {
			body = x
		}
	}
	s := summary{}
	onlyPass := true
	nstmts := 0
	if body != nil {
		s = w.summarize(body)
		for _, st := range named(body) {
			if st.Kind() == "comment" {
				continue
			}
			nstmts++
			switch st.Kind() {
			case "pass_statement", "continue_statement":
			case "expression_statement":
				if x := st.NamedChild(0); x == nil || x.Kind() != "ellipsis" {
					onlyPass = false
				}
			default:
				onlyPass = false
			}
		}
	}
	// Comments between the except line and its block belong to it too.
	for _, x := range named(c) {
		if x.Kind() == "comment" {
			s.comments = append(s.comments, strings.ToLower(indexer.Truncate(w.text(x), maxFrag)))
		}
	}
	usesAlias := false
	if alias != "" {
		for _, nm := range s.names {
			if nm == alias {
				usesAlias = true
			}
		}
	}
	return map[string]any{
		"types": orEmpty(types), "bare": len(types) == 0, "broad": isBroad(types), "alias": alias, "uses_alias": usesAlias,
		"only_pass": onlyPass && nstmts > 0, "statements": int64(nstmts),
		"raises": s.hasRaise, "returns": s.hasReturn, "return_kinds": orEmpty(s.returnKinds),
		"continues": s.hasContinue, "breaks": s.hasBreak,
		"calls": orEmpty(s.calls), "comments": orEmpty(s.comments), "names": orEmpty(s.names),
	}
}

func (w *walker) except(c, try *node) {
	f := w.handlerFacts(c)
	var tryCalls []any
	if b := try.ChildByFieldName("body"); b != nil {
		tryCalls = w.summarize(b).calls
		// The try body's lines, so the call graph can add what the body
		// does through local helpers (try_effects).
		f["try_line"], f["try_end_line"] = int64(line(b)), int64(b.EndRow())+1
	}
	f["try_calls"] = orEmpty(tryCalls)
	f["try_effects"] = []any{} // filled by the call graph
	f["loop_depth"] = int64(w.loopDepth)
	f["in_async"] = w.fn().async
	f["in_function"] = len(w.fns) > 1
	f["in_route"] = w.fn().route
	f["function"] = w.fn().name
	w.add(indexer.SiteExcept, c, f)
}

func (w *walker) loop(n *node) {
	kind := "for"
	if n.Kind() == "while_statement" {
		kind = "while"
	}
	async := false
	for _, c := range children(n) {
		if c.Kind() == "async" {
			async = true
		}
	}
	body := n.ChildByFieldName("body")
	if body == nil {
		return
	}
	s := w.summarize(body)
	infinite := false
	iterCall := ""
	if kind == "while" {
		if c := n.ChildByFieldName("condition"); c != nil && c.Kind() == "true" {
			infinite = true
		}
	} else if r := n.ChildByFieldName("right"); r != nil && r.Kind() == "call" {
		iterCall, _ = w.resolve(r.ChildByFieldName("function"))
	}
	// Try statements that belong to this loop (not to a nested loop).
	var handlers, tryCalls []any
	tryExits := false
	var findTries func(*node)
	findTries = func(x *node) {
		switch x.Kind() {
		case "function_definition", "class_definition", "lambda", "for_statement", "while_statement":
			return
		case "try_statement":
			if b := x.ChildByFieldName("body"); b != nil {
				ts := w.summarize(b)
				tryCalls = append(tryCalls, ts.calls...)
				if ts.hasBreak || ts.hasReturn {
					tryExits = true
				}
			}
			for _, c := range named(x) {
				switch c.Kind() {
				case "except_clause", "except_group_clause":
					handlers = append(handlers, w.handlerFacts(c))
				case "else_clause":
					es := w.summarize(c)
					if es.hasBreak || es.hasReturn {
						tryExits = true
					}
				}
			}
		}
		for _, c := range named(x) {
			findTries(c)
		}
	}
	findTries(body)
	w.add(indexer.SiteLoop, n, map[string]any{
		"kind": kind, "async": async, "infinite": infinite, "iter_call": iterCall,
		"calls": orEmpty(s.calls), "try_calls": orEmpty(tryCalls), "handlers": orEmpty(handlers),
		"try_exits": tryExits, "breaks": s.hasBreak, "returns": s.hasReturn,
		"strings": orEmpty(s.strings), "names": orEmpty(s.names),
		"in_async": w.fn().async, "loop_depth": int64(w.loopDepth), "function": w.fn().name,
		"fn_strings": orEmpty(w.fn().strings), "fn_names": orEmpty(w.fn().names),
	})
}

func sortedKeys(m map[string]bool) []any {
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

// isMutableLiteral reports a list, dict or set display, a comprehension of
// one, or a call to list(), dict(), set(), defaultdict(...) or deque(...).
func isMutableLiteral(w *walker, v *node) bool {
	switch v.Kind() {
	case "list", "dictionary", "set", "list_comprehension", "dictionary_comprehension", "set_comprehension":
		return true
	case "call":
		switch w.text(v.ChildByFieldName("function")) {
		case "list", "dict", "set", "defaultdict", "collections.defaultdict", "deque", "collections.deque", "OrderedDict", "collections.OrderedDict":
			return true
		}
	}
	return false
}
