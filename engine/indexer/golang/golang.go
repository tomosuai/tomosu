// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package golang indexes Go source with tree-sitter.
//
// It records the same neutral facts as the Python and JavaScript indexers —
// calls, error handlers, loops, functions, SQL strings and log statements — so
// a check reads the same field names whatever the language. Names are resolved
// through imports and simple local assignments, so `http.Get(...)` after
// `import "net/http"` is reported as `net/http.Get`, and `c.Do(...)` after
// `c := &http.Client{}` as `net/http.Client.Do`.
//
// Where Go has no equivalent of a Python construct the fact is still present
// with a neutral value, so one condition can serve several languages:
//
//   - a call's `kwargs` are the field names of its composite literal argument
//     (`&http.Client{Timeout: d}` reports kwargs ["Timeout"]), which is the
//     closest Go has to named settings;
//   - an `except` site is an `if err != nil` block, because Go reports failure
//     by value rather than by exception. It is always `broad` — Go cannot
//     branch on an error type without a type switch — and `raises` means the
//     block returns the error onward;
//   - `defer` statements in the enclosing function are recorded on call sites
//     as `fn_defers`, so resource-lifecycle checks can see whether a cleanup
//     call exists at all.
package golang

import (
	"errors"
	"github.com/tomosuai/tomosu/engine/indexer/errcheck"
	"github.com/tomosuai/tomosu/engine/indexer/spans"
	"regexp"
	"sort"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/tsnode"
)

func init() {
	indexer.Register(Lang, func() indexer.Language { return New() })
}

// Lang is the language name, as a check's scope.languages names it.
const Lang = "go"

// maxFileLen skips generated bundles and vendored blobs.
const maxFileLen = 2 << 20

// ErrTooLarge is returned for files past maxFileLen.
var ErrTooLarge = errors.New("file too large to index")

type (
	node      = tsnode.Node
	kindTable = tsnode.KindTable
)

// Indexer implements indexer.Language for Go.
type Indexer struct {
	p     *sitter.Parser
	kinds *kindTable
}

// New returns a fresh Go indexer.
func New() *Indexer { return &Indexer{} }

// Name implements indexer.Language.
func (ix *Indexer) Name() string { return Lang }

// Extensions implements indexer.Language.
func (ix *Indexer) Extensions() []string { return []string{".go"} }

// Close implements indexer.Language.
func (ix *Indexer) Close() {
	if ix.p != nil {
		ix.p.Close()
		ix.p = nil
	}
}

func (ix *Indexer) ready() error {
	if ix.p != nil {
		return nil
	}
	l := sitter.NewLanguage(tsgo.Language())
	p := sitter.NewParser()
	if err := p.SetLanguage(l); err != nil {
		p.Close()
		return err
	}
	ix.p, ix.kinds = p, tsnode.NewKindTable(l)
	return nil
}

// Index implements indexer.Language.
func (ix *Indexer) Index(p string, src []byte) (indexer.File, error) {
	f := indexer.File{Path: p, Language: Lang, SHA256: indexer.Sum(src),
		Lines: strings.Count(string(src), "\n") + 1}
	if len(src) > maxFileLen {
		return f, ErrTooLarge
	}
	if err := ix.ready(); err != nil {
		return f, err
	}
	tree := ix.p.Parse(src, nil)
	if tree == nil {
		return f, errors.New("parser returned no tree")
	}
	root := tsnode.CopyTree(tree, src, ix.kinds)
	tree.Close()

	w := &walker{src: src, imports: map[string]string{}, modules: map[string]bool{}, handlers: map[string]map[string]any{}}
	w.fns = []*fnCtx{{vars: map[string]string{}, sources: map[string]map[string]any{}}}
	w.fns[0].scope = w.scanScope(root, nil, true)
	w.collectImports(root)
	w.errors = tsnode.CountErrors(root)
	w.visit(root)
	shared, spawns := w.sharedState(root)

	f.Facts = map[string]any{
		"shared_state":      shared,
		"spawns_goroutines": int64(spawns),
		"path":              p,
		"language":          Lang,
		"imports":           sortedKeys(w.modules),
		"is_test":           indexer.IsTestPath(p) || strings.HasSuffix(p, "_test.go"),
		"has_main":          w.hasMain,
		"parse_errors":      int64(w.errors),
	}
	f.ParseErrors = w.errors
	f.Sites = w.sites
	indexer.MarkRoutes(&f, w.handlers)
	indexer.AnnotateExitPaths(&f, false, false)
	indexer.AnnotateService(&f, indexer.GoService)
	indexer.MarkSharedWrites(&f)
	indexer.AnnotateAgents(&f)
	errcheck.Annotate(&f, root, src, Lang)
	spans.Annotate(&f, root, src, Lang)
	return f, nil
}

// --- walker ---

type fnCtx struct {
	name, qual string
	vars       map[string]string // local name -> resolved type or callee
	defers     []any             // resolved callees of defer statements
	calls      []any
	strings    []any
	names      []any
	isMethod   bool
	sources    map[string]map[string]any // local name -> the call that produced it
	scope      *indexer.Scope            // single-assignment literal names
}

type walker struct {
	handlers map[string]map[string]any // handler function name -> route, from registrations
	src      []byte
	imports  map[string]string // bound name -> import path
	modules  map[string]bool
	fns      []*fnCtx
	// litDefers holds, per enclosing function literal, what it defers.
	litDefers [][]any
	sites     []indexer.Site
	errors    int
	hasMain   bool
	loopN     int
	scopeN    int        // loops between here and the nearest enclosing function or func literal
	goN       int        // depth inside `go` statements
	errN      int        // depth inside an `if err != nil` block
	results   [][]string // declared result types of each enclosing function or func literal
}

func (w *walker) fn() *fnCtx { return w.fns[len(w.fns)-1] }

func (w *walker) text(n *node) string {
	if n == nil {
		return ""
	}
	return n.Utf8Text(w.src)
}

func named(n *node) []*node { return n.NamedKids() }

func sortedKeys(m map[string]bool) []any {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	as := make([]any, len(out))
	for i, s := range out {
		as[i] = s
	}
	return as
}

func orEmpty(v []any) []any {
	if v == nil {
		return []any{}
	}
	return v
}

// --- imports ---

// collectImports binds each import's local name to its path. Without an alias
// the bound name is the path's last element, which is right for the vast
// majority of Go packages and wrong only where a package renames itself; such
// a call simply stays unresolved rather than resolving to the wrong thing.
// goPackageName is the name a package is used by when imported without an
// alias: the last path element, skipping a major-version suffix (.../v9 is
// package redis in github.com/redis/go-redis/v9) and gopkg.in's .vN (yaml.v3
// is yaml). Packages named differently from their path (go-redis/v9's
// "redis") still need the call to resolve through a typed variable.
func goPackageName(p string) string {
	parts := strings.Split(p, "/")
	name := parts[len(parts)-1]
	if len(parts) > 1 && len(name) > 1 && name[0] == 'v' && strings.Trim(name[1:], "0123456789") == "" {
		name = parts[len(parts)-2]
	}
	if i := strings.Index(name, ".v"); i > 0 && strings.Trim(name[i+2:], "0123456789") == "" {
		name = name[:i]
	}
	// A package name cannot contain "-": repositories named go-redis or
	// retry-go hold packages redis and retry.
	name = strings.TrimSuffix(strings.TrimPrefix(name, "go-"), "-go")
	if i := strings.LastIndex(name, "-"); i >= 0 {
		name = name[i+1:]
	}
	return name
}

func (w *walker) collectImports(n *node) {
	if n.Kind() == "import_spec" {
		pathNode := n.ChildByFieldName("path")
		if pathNode == nil {
			return
		}
		p := strings.Trim(w.text(pathNode), `"`+"`")
		if p == "" {
			return
		}
		w.modules[p] = true
		name := goPackageName(p)
		if a := n.ChildByFieldName("name"); a != nil {
			alias := w.text(a)
			if alias == "_" || alias == "." {
				return
			}
			name = alias
		}
		w.imports[name] = p
		return
	}
	for _, c := range named(n) {
		w.collectImports(c)
	}
}

// resolve returns the dotted name an expression refers to, using imports and
// tracked local assignments, and whether its base was resolved.
func (w *walker) resolve(n *node) (string, bool) {
	if n == nil {
		return "", false
	}
	switch n.Kind() {
	case "identifier", "package_identifier", "field_identifier", "type_identifier":
		name := w.text(n)
		for i := len(w.fns) - 1; i >= 0; i-- {
			if t, ok := w.fns[i].vars[name]; ok {
				return t, true
			}
		}
		if p, ok := w.imports[name]; ok {
			return p, true
		}
		return name, false
	case "selector_expression":
		base, ok := w.resolve(n.ChildByFieldName("operand"))
		return base + "." + w.text(n.ChildByFieldName("field")), ok
	case "call_expression":
		return w.resolve(n.ChildByFieldName("function"))
	case "unary_expression": // &http.Client{...}
		if c := n.NamedChild(0); c != nil {
			return w.resolve(c)
		}
	case "composite_literal":
		return w.resolve(n.ChildByFieldName("type"))
	case "parenthesized_expression":
		if c := n.NamedChild(0); c != nil {
			return w.resolve(c)
		}
	case "type_conversion_expression":
		return w.resolve(n.ChildByFieldName("type"))
	case "pointer_type":
		if c := n.NamedChild(0); c != nil {
			return w.resolve(c)
		}
	case "qualified_type":
		base, ok := w.resolve(n.ChildByFieldName("package"))
		return base + "." + w.text(n.ChildByFieldName("name")), ok
	}
	return "", false
}

// --- traversal ---

func (w *walker) visit(n *node) {
	switch n.Kind() {
	case "function_declaration", "method_declaration":
		w.function(n)
		return
	case "for_statement":
		w.loop(n)
		return
	case "go_statement":
		w.goN++
		for _, c := range named(n) {
			w.visit(c)
		}
		w.goN--
		return
	case "func_literal":
		// A literal's body runs on its own call: a loop around the literal
		// does not repeat what the body defers.
		saved := w.scopeN
		w.scopeN = 0
		w.results = append(w.results, w.resultTypes(n))
		// What the literal defers runs when the literal returns, so a call
		// inside it counts its defers too (rows.Close in a transaction
		// callback).
		var lit []any
		if body := n.ChildByFieldName("body"); body != nil {
			lit = w.collectDefers(body)
		}
		w.litDefers = append(w.litDefers, lit)
		for _, c := range named(n) {
			w.visit(c)
		}
		w.litDefers = w.litDefers[:len(w.litDefers)-1]
		w.results = w.results[:len(w.results)-1]
		w.scopeN = saved
		return
	case "if_statement":
		if w.errCheck(n) {
			return
		}
		w.ifMissing(n)
	case "call_expression":
		w.call(n)
	case "composite_literal":
		w.composite(n)
	case "short_var_declaration", "assignment_statement":
		w.assign(n)
	case "defer_statement": // already collected by collectDefers
	case "raw_string_literal", "interpreted_string_literal":
		w.stringLit(n)
	}
	for _, c := range named(n) {
		w.visit(c)
	}
}

func (w *walker) function(n *node) {
	name := w.text(n.ChildByFieldName("name"))
	qual := name
	isMethod := n.Kind() == "method_declaration"
	if isMethod {
		if r := n.ChildByFieldName("receiver"); r != nil {
			if t, _ := w.resolve(recvType(r)); t != "" {
				qual = lastSeg(t) + "." + name
			}
		}
	}
	if name == "main" {
		w.hasMain = true
	}
	ctx := &fnCtx{name: name, qual: qual, isMethod: isMethod, vars: map[string]string{}, sources: map[string]map[string]any{}}
	// Parameter types are bound before the body is walked, so a method called
	// on a parameter resolves: `c *http.Client` makes `c.Do(...)` report
	// net/http.Client.Do.
	var params, paramTypes []any
	var route map[string]any
	if ps := n.ChildByFieldName("parameters"); ps != nil {
		for _, p := range named(ps) {
			if p.Kind() != "parameter_declaration" {
				continue
			}
			t, ok := w.resolve(p.ChildByFieldName("type"))
			paramTypes = append(paramTypes, t)
			if fw, isHandler := goHandlerParam[t]; isHandler && route == nil {
				route = map[string]any{"method": "", "path": "", "framework": fw}
			}
			for _, id := range named(p) {
				if id.Kind() != "identifier" {
					continue
				}
				pn := w.text(id)
				params = append(params, pn)
				if ok && t != "" {
					ctx.vars[pn] = t
				}
			}
		}
	}
	// Defers are collected before the walk, because a call site reports the
	// function's whole defer list: `defer resp.Body.Close()` written after the
	// request must still be visible to the call that made it.
	body := n.ChildByFieldName("body")
	if body != nil {
		ctx.defers = w.collectDefers(body)
	}
	ctx.scope = w.scanScope(body, params, false)
	ex := w.exits(body)
	results := w.resultTypes(n)
	w.fns = append(w.fns, ctx)
	w.results = append(w.results, results)
	start := len(w.sites)
	if body != nil {
		for _, c := range named(body) {
			w.visit(c)
		}
	}
	w.results = w.results[:len(w.results)-1]
	w.fns = w.fns[:len(w.fns)-1]
	assignedMethods(w.sites[start:])

	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteFunction, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
		Col: int(n.Col()) + 1, Symbol: qual,
		Facts: map[string]any{
			"name": name, "qualname": qual, "async": false, "is_method": isMethod,
			"decorators": []any{}, "params": orEmpty(params), "param_types": orEmpty(paramTypes),
			"exits": orEmpty(ex.Exits), "finally": []any{},
			"calls": orEmpty(ctx.calls), "defers": orEmpty(ctx.defers),
			"route":        route,
			"result_types": strList(results), "returns_error": returnsError(results),
		},
	})
}

// assignedMethods gives each call whose result is stored in a variable the
// names of the methods later called on that variable in the same function
// (`rows, err := db.Query(...)` then `rows.Close()` gives ["Close"]), so a
// check can see an explicit release, not only a deferred one.
func assignedMethods(sites []indexer.Site) {
	byRecv := map[string][]any{}
	for _, s := range sites {
		if s.Kind != indexer.SiteCall {
			continue
		}
		if r, _ := s.Facts["receiver"].(string); r != "" {
			if nm, _ := s.Facts["name"].(string); nm != "" {
				byRecv[r] = append(byRecv[r], nm)
			}
		}
	}
	for i := range sites {
		s := &sites[i]
		if s.Kind != indexer.SiteCall {
			continue
		}
		v, _ := s.Facts["assigned_to"].(string)
		if v == "" || v == "_" {
			continue
		}
		s.Facts["assigned_methods"] = orEmpty(byRecv[v])
	}
}

// collectDefers returns the resolved callees of every defer in a function
// body, without descending into nested function literals, whose defers run on
// their own exit rather than the enclosing function's.
// defersHere lists what is deferred around the current position: by the
// enclosing function and by every function literal the position is inside.
func (w *walker) defersHere() []any {
	out := append([]any{}, w.fn().defers...)
	for _, l := range w.litDefers {
		out = append(out, l...)
	}
	return out
}

func (w *walker) collectDefers(body *node) []any {
	var out []any
	var walk func(*node)
	walk = func(n *node) {
		switch n.Kind() {
		case "func_literal":
			return
		case "defer_statement":
			if c := n.NamedChild(0); c != nil {
				// Resolve the called function, not the call expression, so the
				// entry matches a call site's callee (os.Open.Close, not f.Close).
				target := c
				if c.Kind() == "call_expression" {
					if fn := c.ChildByFieldName("function"); fn != nil {
						target = fn
					}
				}
				if r, _ := w.resolve(target); r != "" {
					out = append(out, r)
				} else {
					out = append(out, w.text(c))
				}
			}
			return
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return out
}

func recvType(r *node) *node {
	for _, p := range named(r) {
		if p.Kind() == "parameter_declaration" {
			return p.ChildByFieldName("type")
		}
	}
	return nil
}

func lastSeg(s string) string {
	if i := strings.LastIndex(s, "."); i >= 0 {
		return s[i+1:]
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}
	return s
}

// assign tracks `c := &http.Client{}` so a later `c.Do(...)` resolves.
func (w *walker) assign(n *node) {
	left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
	if left == nil || right == nil {
		return
	}
	lefts, rights := named(left), named(right)
	// `v, err := f()` and `v, ok := m[k]`: every name on the left comes from
	// the single expression on the right.
	if len(rights) == 1 && len(lefts) > 1 {
		src := w.sourceOf(rights[0])
		for _, l := range lefts {
			if l.Kind() == "identifier" && w.text(l) != "_" {
				w.fn().sources[w.text(l)] = src
			}
		}
	}
	for i, l := range lefts {
		if l.Kind() != "identifier" || i >= len(rights) {
			continue
		}
		name := w.text(l)
		if name == "_" {
			continue
		}
		if len(rights) == len(lefts) {
			w.fn().sources[name] = w.sourceOf(rights[i])
		}
		if t, ok := w.resolve(rights[i]); ok && t != "" {
			w.fn().vars[name] = t
		} else {
			delete(w.fn().vars, name)
		}
	}
}

// --- calls ---

func (w *walker) call(n *node) {
	callee, resolved := w.resolve(n.ChildByFieldName("function"))
	args := n.ChildByFieldName("arguments")
	var kwargs []any
	kwarg := map[string]any{}
	argTexts := []any{}
	argValues := map[string]any{}
	kwargValues := map[string]any{}
	argVars, kwargVars := map[string]any{}, map[string]any{}
	nargs := int64(0)
	if args != nil {
		for _, a := range named(args) {
			if a.Kind() == "comment" {
				continue
			}
			if v, ok := goLiteral(w.text(a)); ok {
				argValues[strconv.FormatInt(nargs, 10)] = v
			} else if v, ok := w.constValue(w.text(a)); ok {
				argValues[strconv.FormatInt(nargs, 10)] = v
				argVars[strconv.FormatInt(nargs, 10)] = w.text(a)
			}
			argTexts = append(argTexts, w.text(a))
			nargs++
			// A composite literal argument is Go's named-settings equivalent.
			lit := a
			if lit.Kind() == "unary_expression" && lit.NamedChild(0) != nil {
				lit = lit.NamedChild(0)
			}
			if lit.Kind() == "composite_literal" {
				for k, v := range w.literalFields(lit) {
					kwargs = append(kwargs, k)
					kwarg[k] = v
					if lv, ok := goLiteral(v); ok {
						kwargValues[k] = lv
					} else if lv, ok := w.constValue(v); ok {
						kwargValues[k] = lv
						kwargVars[k] = v
					}
				}
			}
		}
	}
	sort.Slice(kwargs, func(i, j int) bool { return kwargs[i].(string) < kwargs[j].(string) })
	name := lastSeg(callee)
	recv := ""
	if sel := n.ChildByFieldName("function"); sel != nil && sel.Kind() == "selector_expression" {
		recv = w.text(sel.ChildByFieldName("operand"))
	}
	w.fn().calls = append(w.fn().calls, map[string]any{"callee": callee, "name": name, "receiver": recv, "args": argTexts})
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteCall, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
		Col: int(n.Col()) + 1, Symbol: w.fn().qual,
		Facts: map[string]any{
			"callee": callee, "resolved": resolved, "name": name,
			"receiver": recv, "receiver_type": w.receiverType(n),
			"kwargs": orEmpty(kwargs), "kwarg": kwarg, "nargs": nargs,
			"args": argTexts, "arg_values": argValues, "kwarg_values": kwargValues,
			"arg_vars": argVars, "kwarg_vars": kwargVars,
			"has_kwargs_splat": false, "has_args_splat": false,
			"is_decorator": false, "is_new": false,
			"in_try": w.errN > 0, "awaited": false,
			"loop_depth":       int64(w.loopN),
			"scope_loop_depth": int64(w.scopeN),
			"in_goroutine":     w.goN > 0,
			"fn_defers":        orEmpty(w.defersHere()),
			"line":             int64(int(n.Row()) + 1),
			"assigned_to":      w.assignedTo(n),
			// value_blank: the call's value is assigned to _ (out, err := f() written as _, err := f()).
			"value_blank": w.valueBlank(n),
			"deferred":    n.Parent() != nil && n.Parent().Kind() == "defer_statement",
			// A call on its own line throws its results, error included, away.
			"discarded": n.Parent() != nil && n.Parent().Kind() == "expression_statement",
			// return f(...): the results go straight to the caller, who then
			// owns them (a response body to close, an error to check).
			"returned": returnedCall(n),
		},
	})
	if lvl := goLogLevel(callee, name, recv); lvl != "" {
		if msg, ok := firstString(argValues, nargs); ok {
			w.sites = append(w.sites, indexer.Site{
				Kind: indexer.SiteLog, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
				Col: int(n.Col()) + 1, Symbol: w.fn().qual,
				Facts: map[string]any{"level": lvl, "template": msg, "logger": recv, "in_except": w.errN > 0},
			})
		}
	}
	if goRouteRegister.MatchString(name) && nargs >= 2 {
		if path, ok := argValues["0"].(string); ok && strings.HasPrefix(path, "/") {
			method := strings.ToUpper(name)
			if !goHTTPMethod[method] {
				method = ""
			}
			if h, ok := argTexts[nargs-1].(string); ok && goIdent.MatchString(h) {
				w.handlers[lastSeg(h)] = map[string]any{"method": method, "path": path, "framework": ""}
			}
		}
	}
	if goRegexCall[callee] {
		if pat, ok := argValues["0"].(string); ok {
			w.sites = append(w.sites, indexer.Site{
				Kind: indexer.SiteRegex, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
				Col: int(n.Col()) + 1, Symbol: w.fn().qual,
				Facts: indexer.RegexFacts(pat, indexer.RegexLinear, callee, map[string]any{
					"function": w.fn().qual, "loop_depth": int64(w.loopN), "in_function": w.fn().qual != "",
				}),
			})
		}
	}
}

// goHandlerParam maps the parameter types that make a function a request
// handler to their framework.
var goHandlerParam = map[string]string{
	"net/http.ResponseWriter":             "net/http",
	"github.com/gin-gonic/gin.Context":    "gin",
	"github.com/labstack/echo/v4.Context": "echo",
	"github.com/labstack/echo.Context":    "echo",
	"github.com/gofiber/fiber/v2.Ctx":     "fiber",
	"github.com/gofiber/fiber/v3.Ctx":     "fiber",
	"github.com/gofiber/fiber.Ctx":        "fiber",
}

var (
	goRouteRegister = regexp.MustCompile(`^(HandleFunc|Handle|GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|Any|Get|Post|Put|Delete|Patch|Head|Options|All|Method|MethodFunc)$`)
	goIdent         = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)
	goHTTPMethod    = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true}
	goLoggerRecv    = regexp.MustCompile(`(?i)(^|\.)(log|logger|lg|l|zap|sugar|slog|zl|zlog|entry|\w*logger|\w*_log)$`)
)

// goLogLevel returns the level of a logging call: the standard log and
// log/slog packages, and logger values such as zap, zerolog and logrus.
func goLogLevel(callee, name, recv string) string {
	base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, "Context"), "f"), "w")
	base = strings.TrimSuffix(base, "ln")
	lvl := map[string]string{
		"Print": "info", "Debug": "debug", "Info": "info", "Warn": "warning", "Warning": "warning",
		"Error": "error", "Fatal": "critical", "Panic": "critical", "Log": "info",
	}[base]
	if lvl == "" {
		return ""
	}
	if strings.HasPrefix(callee, "log.") || strings.HasPrefix(callee, "log/slog.") || goLoggerRecv.MatchString(recv) {
		return lvl
	}
	return ""
}

// firstString returns the first literal string argument.
func firstString(values map[string]any, n int64) (string, bool) {
	for i := int64(0); i < n; i++ {
		if s, ok := values[strconv.FormatInt(i, 10)].(string); ok {
			return s, true
		}
	}
	return "", false
}

// sourceOf describes the expression a local value came from: the call's
// callee, or the kind of expression (a map lookup, a type assertion).
func (w *walker) sourceOf(n *node) map[string]any {
	for n != nil && (n.Kind() == "unary_expression" || n.Kind() == "parenthesized_expression") && n.NamedChild(0) != nil {
		n = n.NamedChild(0)
	}
	if n == nil {
		return nil
	}
	switch n.Kind() {
	case "call_expression":
		callee, _ := w.resolve(n.ChildByFieldName("function"))
		recv := ""
		if sel := n.ChildByFieldName("function"); sel != nil && sel.Kind() == "selector_expression" {
			recv = w.text(sel.ChildByFieldName("operand"))
		}
		return map[string]any{"kind": "call", "callee": callee, "name": lastSeg(callee), "receiver": recv, "receiver_type": w.receiverType(n), "awaited": false}
	case "index_expression":
		return map[string]any{"kind": "map_lookup", "callee": "", "name": "", "receiver": w.text(n.ChildByFieldName("operand")), "receiver_type": "", "awaited": false}
	case "type_assertion_expression":
		return map[string]any{"kind": "type_assertion", "callee": "", "name": "", "receiver": w.text(n.ChildByFieldName("operand")), "receiver_type": "", "awaited": false}
	case "unary_expression_receive", "receive_expression":
		return map[string]any{"kind": "receive", "callee": "", "name": "", "receiver": "", "receiver_type": "", "awaited": false}
	}
	return nil
}

// ifMissing records `if x == nil {` and `if !ok {` as if_none sites, the
// Go form of a branch taken when a value is missing. err checks are
// handled by errCheck.
func (w *walker) ifMissing(n *node) {
	cond := n.ChildByFieldName("condition")
	body := n.ChildByFieldName("consequence")
	if cond == nil || body == nil {
		return
	}
	v, kind := "", ""
	switch cond.Kind() {
	case "binary_expression":
		l, r := cond.ChildByFieldName("left"), cond.ChildByFieldName("right")
		op := cond.ChildByFieldName("operator")
		if l == nil || r == nil || op == nil || w.text(op) != "==" {
			return
		}
		if r.Kind() == "nil" && l.Kind() == "identifier" {
			v = w.text(l)
		} else if l.Kind() == "nil" && r.Kind() == "identifier" {
			v = w.text(r)
		}
		kind = "nil"
	case "unary_expression":
		if op := cond.ChildByFieldName("operator"); op != nil && w.text(op) == "!" {
			if a := cond.ChildByFieldName("operand"); a != nil && a.Kind() == "identifier" {
				v, kind = w.text(a), "not_ok"
			}
		}
	}
	if v == "" || v == "err" {
		return
	}
	var bodyCalls []any
	var walk func(*node)
	walk = func(x *node) {
		if x.Kind() == "call_expression" {
			callee, _ := w.resolve(x.ChildByFieldName("function"))
			bodyCalls = append(bodyCalls, map[string]any{"callee": callee, "name": lastSeg(callee), "receiver": ""})
		}
		if x.Kind() == "func_literal" {
			return
		}
		for _, c := range named(x) {
			walk(c)
		}
	}
	walk(body)
	src := w.fn().sources[v]
	if src == nil {
		src = map[string]any{}
	}
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteIfNone, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
		Col: int(n.Col()) + 1, Symbol: w.fn().qual,
		Facts: map[string]any{
			"var": v, "check": kind, "source": src, "body_calls": orEmpty(bodyCalls),
			"function_calls": orEmpty(w.fn().calls), "in_async": false, "loop_depth": int64(w.loopN),
		},
	})
}

// goRegexCall lists the regexp functions whose first argument is a pattern.
// Go's regexp engine is RE2: linear time, no catastrophic backtracking.
var goRegexCall = map[string]bool{
	"regexp.Compile": true, "regexp.MustCompile": true, "regexp.CompilePOSIX": true,
	"regexp.MustCompilePOSIX": true, "regexp.MatchString": true, "regexp.Match": true,
}

// sharedState finds package-level mutable variables and records writes to
// them from functions (shared_write sites, with under_lock and in_goroutine),
// and every go statement (spawn sites).
func (w *walker) sharedState(root *node) ([]any, int) {
	state := []any{}
	pkg := map[string]string{} // name -> kind
	for _, d := range named(root) {
		if d.Kind() != "var_declaration" {
			continue
		}
		var specs []*node
		for _, c := range named(d) {
			if c.Kind() == "var_spec" {
				specs = append(specs, c)
			} else if c.Kind() == "var_spec_list" {
				for _, cc := range named(c) {
					if cc.Kind() == "var_spec" {
						specs = append(specs, cc)
					}
				}
			}
		}
		for _, sp := range specs {
			typ := w.text(sp.ChildByFieldName("type"))
			val := w.text(sp.ChildByFieldName("value"))
			kind := goStateKind(typ, val)
			if kind == "" {
				continue
			}
			for _, c := range named(sp) {
				if c.Kind() == "identifier" && w.text(c) != "_" {
					pkg[w.text(c)] = kind
					state = append(state, map[string]any{"name": w.text(c), "kind": kind, "scope": "package", "line": int64(int(c.Row()) + 1)})
				}
			}
		}
	}
	spawns := 0
	for _, d := range named(root) {
		if d.Kind() == "function_declaration" || d.Kind() == "method_declaration" {
			spawns += w.goFunctionState(d, pkg)
		}
	}
	return state, spawns
}

// goStateKind classifies a package variable by its type or initial value;
// sync and atomic types protect themselves and are not reported.
func goStateKind(typ, val string) string {
	t := strings.TrimSpace(typ)
	v := strings.TrimSpace(val)
	switch {
	case strings.HasPrefix(t, "sync.") || strings.HasPrefix(t, "atomic.") || strings.HasPrefix(t, "*sync.") ||
		strings.HasPrefix(v, "sync.") || strings.HasPrefix(v, "&sync.") || strings.HasPrefix(v, "atomic."):
		return ""
	case strings.HasPrefix(t, "map[") || strings.HasPrefix(v, "map[") || strings.HasPrefix(v, "make(map"):
		return "map"
	case strings.HasPrefix(t, "[]") || strings.HasPrefix(v, "[]") || strings.HasPrefix(v, "make([]"):
		return "list"
	case regexp.MustCompile(`^(u?int(8|16|32|64)?|float(32|64))$`).MatchString(t) || (t == "" && regexp.MustCompile(`^-?[0-9]`).MatchString(v)):
		return "counter"
	case strings.HasPrefix(t, "*") || strings.HasPrefix(v, "&"):
		return "object"
	}
	return ""
}

func (w *walker) goFunctionState(fn *node, pkg map[string]string) int {
	body := fn.ChildByFieldName("body")
	if body == nil {
		return 0
	}
	fnText := w.text(fn)
	hasWG := strings.Contains(fnText, "WaitGroup") || strings.Contains(fnText, "errgroup") || strings.Contains(fnText, ".Wait()")
	hasCtx := regexp.MustCompile(`\bctx\b|context\.`).MatchString(fnText)
	locals := map[string]bool{}
	if ps := fn.ChildByFieldName("parameters"); ps != nil {
		for _, p := range named(ps) {
			for _, id := range named(p) {
				if id.Kind() == "identifier" {
					locals[w.text(id)] = true
				}
			}
		}
	}
	// Lock regions: X.Lock() until X.Unlock(), or to the end with a
	// deferred unlock.
	type span struct{ a, b int }
	var locked []span
	open := map[string]int{}
	var scanLocks func(n *node)
	scanLocks = func(n *node) {
		if n.Kind() == "call_expression" {
			if sel := n.ChildByFieldName("function"); sel != nil && sel.Kind() == "selector_expression" {
				recv, m := w.text(sel.ChildByFieldName("operand")), w.text(sel.ChildByFieldName("field"))
				ln := int(n.Row()) + 1
				switch m {
				case "Lock", "RLock":
					open[recv] = ln
				case "Unlock", "RUnlock":
					if a, ok := open[recv]; ok {
						end := ln
						if n.Parent() != nil && n.Parent().Kind() == "defer_statement" {
							end = int(fn.EndRow()) + 1
						}
						locked = append(locked, span{a, end})
						delete(open, recv)
					}
				}
			}
		}
		if n.Kind() == "short_var_declaration" {
			if l := n.ChildByFieldName("left"); l != nil {
				for _, id := range named(l) {
					locals[w.text(id)] = true
				}
			}
		}
		for _, c := range named(n) {
			scanLocks(c)
		}
	}
	scanLocks(body)
	under := func(l int) bool {
		for _, s := range locked {
			if l >= s.a && l <= s.b {
				return true
			}
		}
		return false
	}
	spawns := 0
	add := func(at *node, name, op string, inGo bool) {
		w.sites = append(w.sites, indexer.Site{Kind: indexer.SiteSharedWrite, Line: int(at.Row()) + 1, EndLine: int(at.EndRow()) + 1,
			Col: int(at.Col()) + 1, Facts: map[string]any{"var": name, "scope": "package", "op": op,
				"under_lock": under(int(at.Row()) + 1), "in_goroutine": inGo}})
	}
	isPkg := func(x *node) (string, bool) {
		for x != nil && (x.Kind() == "index_expression" || x.Kind() == "selector_expression") {
			x = x.ChildByFieldName("operand")
		}
		if x == nil || x.Kind() != "identifier" {
			return "", false
		}
		n := w.text(x)
		_, ok := pkg[n]
		return n, ok && !locals[n]
	}
	var loopVars []map[string]bool
	var walk func(n *node, inGo bool, loopDepth int)
	walk = func(n *node, inGo bool, loopDepth int) {
		switch n.Kind() {
		case "go_statement":
			spawns++
			call := n.NamedChild(0)
			facts := map[string]any{"func_literal": false, "callee": "", "in_loop": loopDepth > 0,
				"captures_loop_var": false, "fn_has_waitgroup": hasWG, "fn_has_context": hasCtx, "recovers": false}
			if call != nil && call.Kind() == "call_expression" {
				f := call.ChildByFieldName("function")
				if f != nil && f.Kind() == "func_literal" {
					facts["func_literal"] = true
					bodyText := w.text(f)
					facts["recovers"] = strings.Contains(bodyText, "recover()")
					args := w.text(call.ChildByFieldName("arguments"))
					for _, vars := range loopVars {
						for v := range vars {
							if regexp.MustCompile(`\b`+regexp.QuoteMeta(v)+`\b`).MatchString(bodyText) &&
								!regexp.MustCompile(`\b`+regexp.QuoteMeta(v)+`\b`).MatchString(args) {
								facts["captures_loop_var"] = true
							}
						}
					}
					walk(f, true, loopDepth)
				} else if f != nil {
					c, _ := w.resolve(f)
					facts["callee"] = c
				}
			}
			w.sites = append(w.sites, indexer.Site{Kind: indexer.SiteSpawn, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
				Col: int(n.Col()) + 1, Facts: facts})
			return
		case "for_statement":
			vars := map[string]bool{}
			if cl := goLoopClause(n); cl != nil {
				if cl.Kind() == "range_clause" {
					if l := cl.ChildByFieldName("left"); l != nil {
						for _, id := range named(l) {
							if id.Kind() == "identifier" && w.text(id) != "_" {
								vars[w.text(id)] = true
							}
						}
					}
				} else if cl.Kind() == "for_clause" {
					if in := cl.ChildByFieldName("initializer"); in != nil && in.Kind() == "short_var_declaration" {
						for _, id := range named(in.ChildByFieldName("left")) {
							vars[w.text(id)] = true
						}
					}
				}
			}
			loopVars = append(loopVars, vars)
			for _, c := range named(n) {
				walk(c, inGo, loopDepth+1)
			}
			loopVars = loopVars[:len(loopVars)-1]
			return
		case "assignment_statement":
			op := "assign"
			if o := w.text(n.ChildByFieldName("operator")); o != "" && o != "=" {
				op = "augmented"
			}
			for _, l := range named(n.ChildByFieldName("left")) {
				name, ok := isPkg(l)
				if !ok {
					continue
				}
				switch {
				case l.Kind() == "index_expression":
					add(n, name, "subscript", inGo)
				case strings.HasPrefix(w.text(n.ChildByFieldName("right")), "append("):
					add(n, name, "append", inGo)
				default:
					add(n, name, op, inGo)
				}
			}
		case "inc_statement", "dec_statement":
			if name, ok := isPkg(n.NamedChild(0)); ok {
				add(n, name, "augmented", inGo)
			}
		case "call_expression":
			if f := n.ChildByFieldName("function"); f != nil && w.text(f) == "delete" {
				if args := named(n.ChildByFieldName("arguments")); len(args) > 0 {
					if name, ok := isPkg(args[0]); ok {
						add(n, name, "delete", inGo)
					}
				}
			}
		}
		for _, c := range named(n) {
			walk(c, inGo, loopDepth)
		}
	}
	walk(body, false, 0)
	return spawns
}

// assignedTo returns the variable a call's result is stored in:
// `f, err := os.Open(p)` gives f.
// returnedCall reports whether a call's results are returned as they are:
// return f(x) or return f(x), nil.
func returnedCall(call *node) bool {
	p := call.Parent()
	if p != nil && p.Kind() == "expression_list" {
		p = p.Parent()
	}
	return p != nil && p.Kind() == "return_statement"
}

func (w *walker) assignedTo(call *node) string {
	list := call.Parent()
	if list == nil || list.Kind() != "expression_list" {
		return ""
	}
	stmt := list.Parent()
	if stmt == nil || (stmt.Kind() != "short_var_declaration" && stmt.Kind() != "assignment_statement") {
		return ""
	}
	left := stmt.ChildByFieldName("left")
	if left == nil {
		return ""
	}
	idx := 0
	for i, r := range named(list) {
		if r.StartByte() == call.StartByte() {
			idx = i
		}
	}
	ls := named(left)
	if len(named(list)) == 1 {
		idx = 0 // v, err := f(): the first name holds the value
	}
	if idx < len(ls) && ls[idx].Kind() == "identifier" && w.text(ls[idx]) != "_" {
		return w.text(ls[idx])
	}
	return ""
}

// exits lists a function body's returns and panics (Go has no finally;
// defer covers it).
func (w *walker) exits(body *node) indexer.ExitFacts {
	var e indexer.ExitFacts
	if body == nil {
		return e
	}
	var walk func(n *node)
	walk = func(n *node) {
		switch n.Kind() {
		case "func_literal":
			return
		case "return_statement":
			e.Exit(int(n.Row())+1, "return")
		case "call_expression":
			if fn := n.ChildByFieldName("function"); fn != nil {
				switch w.text(fn) {
				case "panic":
					e.Exit(int(n.Row())+1, "panic")
				case "os.Exit", "log.Fatal", "log.Fatalf", "log.Fatalln", "log.Panic", "log.Panicf":
					e.Exit(int(n.Row())+1, "exit")
				}
			}
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return e
}

// constValue resolves an identifier to the literal it was assigned, when it
// is assigned exactly once in the innermost scope that binds it. A
// time.Duration constant such as `5 * time.Second` is not a literal and is
// not resolved.
func (w *walker) constValue(name string) (any, bool) {
	if !goPlainIdent.MatchString(name) {
		return nil, false
	}
	scopes := make([]*indexer.Scope, 0, len(w.fns))
	for _, f := range w.fns {
		scopes = append(scopes, f.scope)
	}
	return indexer.Lookup(scopes, name)
}

var goPlainIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// scanScope records the names a function body (or the package) binds, and
// the literal value of those bound once.
//
// Package variables can be changed from any function or file, so at package
// level only constants count. Closures are walked as part of the function
// that contains them, because they can assign its variables.
func (w *walker) scanScope(body *node, params []any, pkg bool) *indexer.Scope {
	s := indexer.NewScope()
	for _, p := range params {
		if ps, ok := p.(string); ok {
			s.Bind(ps)
		}
	}
	if body == nil {
		return s
	}
	bindList := func(left, right *node) {
		var ls, rs []*node
		if left != nil {
			ls = named(left)
			if left.Kind() == "identifier" {
				ls = []*node{left}
			}
		}
		if right != nil {
			rs = named(right)
			if right.Kind() != "expression_list" {
				rs = []*node{right}
			}
		}
		for i, l := range ls {
			if l.Kind() != "identifier" {
				continue
			}
			if len(ls) == len(rs) {
				if v, ok := goLiteral(w.text(rs[i])); ok {
					s.BindLiteral(w.text(l), v)
					continue
				}
			}
			s.Bind(w.text(l))
		}
	}
	var walk func(n *node)
	walk = func(n *node) {
		switch n.Kind() {
		case "function_declaration", "method_declaration":
			if n != body {
				if nm := n.ChildByFieldName("name"); nm != nil && n.Kind() == "function_declaration" {
					s.Bind(w.text(nm))
				}
				return
			}
		case "short_var_declaration":
			bindList(n.ChildByFieldName("left"), n.ChildByFieldName("right"))
		case "assignment_statement":
			for _, l := range named(n.ChildByFieldName("left")) {
				if l.Kind() == "identifier" {
					s.Bind(w.text(l))
				}
			}
			if l := n.ChildByFieldName("left"); l != nil && l.Kind() == "identifier" {
				s.Bind(w.text(l))
			}
		case "var_spec", "const_spec":
			var names []*node
			for _, c := range named(n) {
				if c.Kind() == "identifier" {
					names = append(names, c)
				}
			}
			val := n.ChildByFieldName("value")
			var vals []*node
			if val != nil {
				vals = named(val)
				if val.Kind() != "expression_list" {
					vals = []*node{val}
				}
			}
			for i, nm := range names {
				if i < len(vals) && len(vals) == len(names) && !(pkg && n.Kind() == "var_spec") {
					if v, ok := goLiteral(w.text(vals[i])); ok {
						s.BindLiteral(w.text(nm), v)
						continue
					}
				}
				s.Bind(w.text(nm))
			}
		case "inc_statement", "dec_statement":
			if c := n.NamedChild(0); c != nil && c.Kind() == "identifier" {
				s.Bind(w.text(c))
			}
		case "range_clause":
			if l := n.ChildByFieldName("left"); l != nil {
				for _, c := range named(l) {
					s.Bind(w.text(c))
				}
				if l.Kind() == "identifier" {
					s.Bind(w.text(l))
				}
			}
		case "type_switch_statement":
			if a := n.ChildByFieldName("alias"); a != nil {
				s.Bind(w.text(a))
			}
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return s
}

// goLiteral returns the value of a Go literal written as text: a number, an
// interpreted or raw string, or true/false.
func goLiteral(t string) (any, bool) {
	t = strings.TrimSpace(t)
	switch {
	case t == "true":
		return true, true
	case t == "false":
		return false, true
	case len(t) >= 2 && strings.HasPrefix(t, "`") && strings.HasSuffix(t, "`"):
		return t[1 : len(t)-1], true
	case strings.HasPrefix(t, `"`):
		if s, err := strconv.Unquote(t); err == nil {
			return s, true
		}
		return nil, false
	}
	return indexer.ParseNumber(t)
}

// composite records a struct literal as a construction site, the Go
// counterpart of JavaScript's `new Client({...})`: `is_new` is true and the
// literal's field names are the kwargs, so a check can ask whether a setting
// such as Timeout was supplied.
func (w *walker) composite(n *node) {
	callee, resolved := w.resolve(n.ChildByFieldName("type"))
	if callee == "" {
		return
	}
	fields := w.literalFields(n)
	kwargs := make([]any, 0, len(fields))
	kwarg := map[string]any{}
	kwargValues := map[string]any{}
	kwargVars := map[string]any{}
	for k, v := range fields {
		kwargs = append(kwargs, k)
		kwarg[k] = v
		if lv, ok := goLiteral(v); ok {
			kwargValues[k] = lv
		} else if lv, ok := w.constValue(v); ok {
			kwargValues[k] = lv
			kwargVars[k] = v
		}
	}
	sort.Slice(kwargs, func(i, j int) bool { return kwargs[i].(string) < kwargs[j].(string) })
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteCall, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
		Col: int(n.Col()) + 1, Symbol: w.fn().qual,
		Facts: map[string]any{
			"callee": callee, "resolved": resolved, "name": lastSeg(callee),
			"receiver": "", "receiver_type": "",
			"kwargs": kwargs, "kwarg": kwarg, "nargs": int64(0),
			"args": []any{}, "arg_values": map[string]any{}, "kwarg_values": kwargValues,
			"arg_vars": map[string]any{}, "kwarg_vars": kwargVars,
			"has_kwargs_splat": false, "has_args_splat": false,
			"is_decorator": false, "is_new": true,
			"in_try": w.errN > 0, "awaited": false,
			"loop_depth": int64(w.loopN),
			"fn_defers":  orEmpty(w.defersHere()),
			"line":       int64(int(n.Row()) + 1),
		},
	})
}

func (w *walker) receiverType(n *node) string {
	sel := n.ChildByFieldName("function")
	if sel == nil || sel.Kind() != "selector_expression" {
		return ""
	}
	t, _ := w.resolve(sel.ChildByFieldName("operand"))
	return t
}

// literalFields returns the field names and literal values of a composite
// literal, so `&http.Client{Timeout: d}` reports Timeout.
func (w *walker) literalFields(lit *node) map[string]string {
	out := map[string]string{}
	body := lit.ChildByFieldName("body")
	if body == nil {
		return out
	}
	for _, el := range named(body) {
		if el.Kind() != "keyed_element" {
			continue
		}
		kids := named(el)
		if len(kids) < 2 {
			continue
		}
		out[w.text(kids[0])] = w.text(kids[1])
	}
	return out
}

// --- loops ---

// goLoopClause returns a for statement's header: a range_clause, a
// for_clause, or the condition of `for cond {}`; nil for `for {}`. The
// grammar gives it no field name.
func goLoopClause(n *node) *node {
	for _, c := range named(n) {
		if c.Kind() != "block" && c.Kind() != "comment" {
			return c
		}
	}
	return nil
}

func (w *walker) loop(n *node) {
	clause := goLoopClause(n)
	infinite := clause == nil
	iterCall := ""
	v := ""
	if clause != nil {
		switch clause.Kind() {
		case "range_clause":
			if l := clause.ChildByFieldName("left"); l != nil {
				if ids := named(l); len(ids) > 0 {
					v = w.text(ids[0])
				}
			}
			iterCall = "range"
		case "for_clause":
			if init := clause.ChildByFieldName("initializer"); init != nil {
				if l := init.ChildByFieldName("left"); l != nil {
					if ids := named(l); len(ids) > 0 {
						v = w.text(ids[0])
					}
				}
			}
		}
	}
	// Calls in the header (`for range time.Tick(d)`, `for rows.Next()`) are
	// sites too. They are visited at the enclosing depth: a range expression
	// runs once, before the loop starts.
	if clause != nil {
		w.visit(clause)
	}
	w.loopN++
	w.scopeN++
	start := len(w.sites)
	if body := n.ChildByFieldName("body"); body != nil {
		for _, c := range named(body) {
			w.visit(c)
		}
	}
	w.scopeN--
	w.loopN--

	var bodyCalls []any
	for _, s := range w.sites[start:] {
		if s.Kind == indexer.SiteCall {
			bodyCalls = append(bodyCalls, map[string]any{
				"callee": s.Facts["callee"], "name": s.Facts["name"], "receiver": s.Facts["receiver"],
			})
		}
	}
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteLoop, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
		Col: int(n.Col()) + 1, Symbol: w.fn().qual,
		Facts: map[string]any{
			"var": v, "source": iterCall, "infinite": infinite, "iter_call": iterCall,
			"body_calls": orEmpty(bodyCalls), "function_calls": orEmpty(w.fn().calls),
			"in_async": false, "loop_depth": int64(w.loopN),
			"try_exits": false, "handlers": []any{},
			"fn_names": []any{}, "fn_strings": orEmpty(w.fn().strings),
		},
	})
}

// --- error handling ---

// errCheck records an `if err != nil` block as an except site, Go's equivalent
// of an error handler. It returns true when it handled the node.
func (w *walker) errCheck(n *node) bool {
	cond := n.ChildByFieldName("condition")
	if cond == nil || !isErrNotNil(cond, w.src) {
		return false
	}
	body := n.ChildByFieldName("consequence")
	if body == nil {
		return false
	}
	// The call that produced err (`if err := f(); err != nil`) is an ordinary
	// site, outside the handler.
	if init := n.ChildByFieldName("initializer"); init != nil {
		w.visit(init)
	}
	// The handled variable (err, runErr, c.lastErr): what the handler must
	// use or return to pass the failure on.
	errVar := ""
	if l := cond.ChildByFieldName("left"); l != nil {
		errVar = w.text(l)
	}
	alias := regexp.MustCompile(`(^|[^\w.])` + regexp.QuoteMeta(errVar) + `\b`)
	w.errN++
	start := len(w.sites)
	var stmts int
	var hasReturn, returnsErr, hasContinue, hasBreak, hasPanic bool
	var comments []any
	for _, c := range named(body) {
		switch c.Kind() {
		case "comment":
			comments = append(comments, strings.TrimSpace(w.text(c)))
			continue
		case "return_statement":
			hasReturn = true
			if t := w.text(c); alias.MatchString(t) || newErrValue.MatchString(t) {
				returnsErr = true
			}
		case "continue_statement":
			hasContinue = true
		case "break_statement":
			hasBreak = true
		}
		if strings.HasPrefix(w.text(c), "panic(") {
			hasPanic = true
		}
		stmts++
		w.visit(c)
	}
	w.errN--

	var calls []any
	for _, s := range w.sites[start:] {
		if s.Kind == indexer.SiteCall {
			calls = append(calls, s.Facts["callee"])
		}
	}
	var fnResults []string
	if len(w.results) > 0 {
		fnResults = w.results[len(w.results)-1]
	}
	returnKinds, assignsOuter, hasGoto, zeroValues := w.handlerShape(body, alias, fnResults)
	// Go reports failure by value, so an error handler cannot select a type
	// without a type switch: it is always broad, and "raises" means the block
	// hands the error onward rather than swallowing it.
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteExcept, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
		Col: int(n.Col()) + 1, Symbol: w.fn().qual,
		Facts: map[string]any{
			"types": []any{}, "bare": false, "broad": true,
			"alias": errVar, "uses_alias": alias.MatchString(w.text(body)),
			"only_pass": stmts == 0, "statements": int64(stmts),
			"raises": returnsErr || hasPanic, "returns": hasReturn,
			"return_kinds": orEmpty(returnKinds), "continues": hasContinue, "breaks": hasBreak, "may_continue": hasContinue || mayContinue(body),
			"calls": orEmpty(calls), "comments": orEmpty(comments),
			"assigns_outer": assignsOuter, "has_goto": hasGoto, "zero_values": orEmpty(zeroValues),
			"alias_used_after": w.usedAfter(n, errVar, alias),
		},
	})
	if len(w.results) > 0 {
		f := w.sites[len(w.sites)-1].Facts
		f["fn_result_types"], f["fn_returns_error"] = strList(fnResults), returnsError(fnResults)
	}
	for _, c := range n.Kids() {
		if c.Field() == "alternative" {
			w.visit(c)
		}
	}
	return true
}

// resultTypes lists the result types a function, method or func literal
// declares, as written: `(*api.Issue, error)` gives ["*api.Issue", "error"],
// `(n, m int)` gives ["int", "int"] and no result gives [].
func (w *walker) resultTypes(fn *node) []string {
	out := []string{}
	r := fn.ChildByFieldName("result")
	if r == nil {
		return out
	}
	if r.Kind() != "parameter_list" {
		return append(out, collapse(w.text(r)))
	}
	for _, p := range named(r) {
		if p.Kind() != "parameter_declaration" && p.Kind() != "variadic_parameter_declaration" {
			continue
		}
		t := collapse(w.text(p.ChildByFieldName("type")))
		n := 0
		for _, id := range named(p) {
			if id.Kind() == "identifier" {
				n++
			}
		}
		for i := 0; i < max(n, 1); i++ {
			out = append(out, t)
		}
	}
	return out
}

func returnsError(results []string) bool {
	return len(results) > 0 && results[len(results)-1] == "error"
}

func strList(v []string) []any {
	out := make([]any, 0, len(v))
	for _, s := range v {
		out = append(out, s)
	}
	return out
}

// handlerShape describes an `if err != nil` block's way out: one kind per
// return statement in it (nested blocks included, func literals not), and
// whether it assigns to a variable declared outside the block, which records
// the failure in state the rest of the function reads.
//
// Return kinds: "bare" (no values), "err" (an error value: the tested
// variable, a sentinel, a constructed or another error variable),
// "nil_error" (the function returns error and the error slot is literally
// nil), "zero_value" (the function has no error result and every value is a
// zero or empty value: nil, 0, "", false, T{}, &T{}) and "other".
//
// It also reports whether the block has a goto, and the distinct values the
// "zero_value" returns hand back, as written (`nil`, `0`, `""`, `&api.Issue{}`):
// a nil pointer or an empty string is often the documented "nothing here" a
// caller checks, while an empty struct or a 0 count reads as a real answer.
func (w *walker) handlerShape(body *node, alias *regexp.Regexp, results []string) ([]any, bool, bool, []any) {
	var kinds, zeros []any
	seenZero := map[string]bool{}
	hasGoto := false
	declared := map[string]bool{}
	var targets []string
	var walk func(n *node)
	walk = func(n *node) {
		switch n.Kind() {
		case "func_literal":
			return
		case "goto_statement":
			hasGoto = true
		case "return_statement":
			k := w.returnKind(n, alias, results)
			kinds = append(kinds, k)
			if k == "zero_value" {
				for _, v := range w.returnValues(n) {
					if t := collapse(w.text(v)); !seenZero[t] {
						seenZero[t] = true
						zeros = append(zeros, t)
					}
				}
			}
		case "short_var_declaration":
			if l := n.ChildByFieldName("left"); l != nil {
				for _, id := range named(l) {
					declared[w.text(id)] = true
				}
			}
		case "var_spec", "const_spec":
			for _, id := range named(n) {
				if id.Kind() == "identifier" {
					declared[w.text(id)] = true
				}
			}
		case "range_clause":
			if l := n.ChildByFieldName("left"); l != nil && strings.Contains(w.text(n), ":=") {
				for _, id := range named(l) {
					declared[w.text(id)] = true
				}
			}
		case "assignment_statement":
			if l := n.ChildByFieldName("left"); l != nil {
				for _, t := range named(l) {
					targets = append(targets, w.baseName(t))
				}
			}
		case "inc_statement", "dec_statement":
			for _, t := range named(n) {
				targets = append(targets, w.baseName(t))
			}
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	outer := false
	for _, t := range targets {
		if t != "" && t != "_" && !declared[t] {
			outer = true
		}
	}
	return kinds, outer, hasGoto, zeros
}

// usedAfter reports whether the tested variable is mentioned again after the
// `if` in the enclosing function, where a later `return err` can still hand
// the failure on. A variable declared in the `if` itself
// (`if err := f(); err != nil`) is out of scope there.
func (w *walker) usedAfter(ifNode *node, errVar string, alias *regexp.Regexp) bool {
	if init := ifNode.ChildByFieldName("initializer"); init != nil && init.Kind() == "short_var_declaration" {
		if l := init.ChildByFieldName("left"); l != nil {
			for _, id := range named(l) {
				if w.text(id) == errVar {
					return false
				}
			}
		}
	}
	for fn := ifNode.Parent(); fn != nil; fn = fn.Parent() {
		switch fn.Kind() {
		case "function_declaration", "method_declaration", "func_literal":
			return alias.Match(w.src[ifNode.EndByte():fn.EndByte()])
		}
	}
	return alias.Match(w.src[ifNode.EndByte():])
}

// baseName gives the variable an assignment target writes through:
// x for x, x.f, x[i] and *x.
func (w *walker) baseName(n *node) string {
	for n != nil {
		switch n.Kind() {
		case "identifier":
			return w.text(n)
		case "selector_expression", "index_expression", "unary_expression":
			n = n.ChildByFieldName("operand")
		case "parenthesized_expression":
			kids := named(n)
			if len(kids) == 0 {
				return ""
			}
			n = kids[0]
		default:
			return ""
		}
	}
	return ""
}

func (w *walker) returnValues(ret *node) []*node {
	var vals []*node
	for _, c := range named(ret) {
		switch c.Kind() {
		case "expression_list":
			vals = append(vals, named(c)...)
		case "comment":
		default:
			vals = append(vals, c)
		}
	}
	return vals
}

func (w *walker) returnKind(ret *node, alias *regexp.Regexp, results []string) string {
	vals := w.returnValues(ret)
	if len(vals) == 0 {
		return "bare"
	}
	if t := w.text(ret); alias.MatchString(t) || newErrValue.MatchString(t) {
		return "err"
	}
	if returnsError(results) {
		if len(vals) == len(results) && w.text(vals[len(vals)-1]) == "nil" {
			return "nil_error"
		}
		return "other"
	}
	for _, v := range vals {
		if !w.isZero(v) {
			return "other"
		}
	}
	return "zero_value"
}

// isZero reports a zero or empty value written out: nil, 0, "", false, T{}
// or &T{}.
func (w *walker) isZero(v *node) bool {
	switch v.Kind() {
	case "nil", "false":
		return true
	case "identifier":
		t := w.text(v)
		return t == "nil" || t == "false"
	case "int_literal", "float_literal":
		f, err := strconv.ParseFloat(strings.ReplaceAll(w.text(v), "_", ""), 64)
		return err == nil && f == 0
	case "interpreted_string_literal", "raw_string_literal":
		t := w.text(v)
		return t == `""` || t == "``"
	case "composite_literal":
		b := v.ChildByFieldName("body")
		if b == nil {
			return false
		}
		for _, c := range named(b) {
			if c.Kind() != "comment" {
				return false
			}
		}
		return true
	case "unary_expression":
		op := v.ChildByFieldName("operator")
		return op != nil && w.text(op) == "&" && w.isZero(v.ChildByFieldName("operand"))
	case "parenthesized_expression":
		kids := named(v)
		return len(kids) == 1 && w.isZero(kids[0])
	}
	return false
}

// newErrValue matches a return that hands back an error other than the one
// tested: a sentinel (ErrTampered, io.EOF), a constructed error
// (errors.New, fmt.Errorf, &MyError{}) or another error variable.
var newErrValue = regexp.MustCompile(`\b(Err[A-Z_]\w*|io\.EOF|errors\.\w+\(|fmt\.Errorf\(|\w*Error\{|\w*Err\(|[a-z]\w*Err\b|err[A-Z]\w*)`)

// isErrNotNil matches the `err != nil` family, including `e != nil` and
// `errors.Is(...)`-free simple comparisons.
func isErrNotNil(cond *node, src []byte) bool {
	if cond.Kind() != "binary_expression" {
		return false
	}
	l, r := cond.ChildByFieldName("left"), cond.ChildByFieldName("right")
	if l == nil || r == nil {
		return false
	}
	if string(src[r.StartByte():r.EndByte()]) != "nil" {
		return false
	}
	// `err == nil` guards the success path, not a failure.
	if op := cond.ChildByFieldName("operator"); op == nil || string(src[op.StartByte():op.EndByte()]) != "!=" {
		return false
	}
	name := strings.ToLower(string(src[l.StartByte():l.EndByte()]))
	return name == "err" || strings.HasSuffix(name, "err") || strings.HasSuffix(name, "error")
}

// --- strings ---

var sqlVerb = strings.NewReplacer()

func (w *walker) stringLit(n *node) {
	txt := strings.Trim(w.text(n), "\"`")
	w.fn().strings = append(w.fn().strings, txt)
	up := strings.ToUpper(strings.TrimSpace(txt))
	for _, v := range []string{"SELECT ", "INSERT ", "UPDATE ", "DELETE ", "CREATE ", "ALTER "} {
		if strings.HasPrefix(up, v) {
			w.sites = append(w.sites, indexer.Site{
				Kind: indexer.SiteSQL, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
				Col: int(n.Col()) + 1, Symbol: w.fn().qual,
				Facts: map[string]any{
					"text": collapse(txt), "verb": strings.TrimSpace(v),
					"loop_depth": int64(w.loopN), "in_call": "",
				},
			})
			return
		}
	}
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// valueBlank reports `_, err := f()` and `_ = f()`: the call's value (its
// first result) is assigned to the blank identifier.
func (w *walker) valueBlank(call *node) bool {
	list := call.Parent()
	if list == nil || list.Kind() != "expression_list" || len(named(list)) != 1 {
		return false
	}
	stmt := list.Parent()
	if stmt == nil || (stmt.Kind() != "short_var_declaration" && stmt.Kind() != "assignment_statement") {
		return false
	}
	left := stmt.ChildByFieldName("left")
	if left == nil {
		return false
	}
	ls := named(left)
	return len(ls) > 0 && w.text(ls[0]) == "_"
}

// mayContinue reports whether a block can continue the loop around it on
// some path: a continue anywhere inside it (if err is one kind, continue),
// not inside a nested loop or function literal of its own.
func mayContinue(n *node) bool {
	for _, c := range named(n) {
		switch c.Kind() {
		case "continue_statement":
			if c.NamedChildCount() == 0 {
				return true
			}
		case "for_statement", "func_literal":
			continue
		}
		if mayContinue(c) {
			return true
		}
	}
	return false
}
