// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package rust indexes Rust source with tree-sitter.
//
// It records the same neutral facts as the other language indexers — calls,
// error handlers, loops, functions, SQL strings and log statements — so a
// check reads the same field names whatever the language. Names are resolved
// through `use` declarations and simple local bindings, so `get(...)` after
// `use reqwest::get` is reported as `reqwest::get`, and `c.send()` after
// `let c = Client::new()` as `reqwest::Client::send`.
//
// Rust has no exceptions and no keyword arguments, so two facts are mapped
// onto what the language does have:
//
//   - an `except` site is an `Err(..)` match arm or an `if let Err(..)` block,
//     because Rust reports failure in the return value. It is `broad` unless
//     the pattern names a concrete error type, and `raises` means the block
//     hands the error onward with `?`, `return Err(..)` or a panic.
//   - a call's `chain` lists the method names of the builder chain it belongs
//     to, which is the closest Rust has to named settings:
//     `Client::builder().timeout(d).build()` reports chain
//     ["builder", "timeout", "build"], so a check can ask whether a setting
//     was ever applied. `kwargs` stays empty.
//
// `.await` and `?` are recorded as `awaited` and `propagates` on the call they
// apply to, so a check can tell a fire-and-forget call from one whose failure
// reaches the caller.
package rust

import (
	"errors"
	"github.com/tomosuai/tomosu/engine/indexer/errcheck"
	"github.com/tomosuai/tomosu/engine/indexer/spans"
	"regexp"
	"sort"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tsrust "github.com/tree-sitter/tree-sitter-rust/bindings/go"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/tsnode"
)

func init() {
	indexer.Register(Lang, func() indexer.Language { return New() })
}

// Lang is the language name, as a check's scope.languages names it.
const Lang = "rust"

// maxFileLen skips generated and vendored blobs.
const maxFileLen = 2 << 20

// ErrTooLarge is returned for files past maxFileLen.
var ErrTooLarge = errors.New("file too large to index")

type (
	node      = tsnode.Node
	kindTable = tsnode.KindTable
)

// Indexer implements indexer.Language for Rust.
type Indexer struct {
	p     *sitter.Parser
	kinds *kindTable
}

// New returns a fresh Rust indexer.
func New() *Indexer { return &Indexer{} }

// Name implements indexer.Language.
func (ix *Indexer) Name() string { return Lang }

// Extensions implements indexer.Language.
func (ix *Indexer) Extensions() []string { return []string{".rs"} }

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
	l := sitter.NewLanguage(tsrust.Language())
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
	w.fns[0].scope = w.scanScope(root, nil)
	w.collectUses(root)
	w.errors = tsnode.CountErrors(root)
	w.visit(root)
	shared := w.sharedState(root)

	f.Facts = map[string]any{
		"path":         p,
		"language":     Lang,
		"imports":      sortedKeys(w.modules),
		"is_test":      indexer.IsTestPath(p) || w.hasTestAttr,
		"has_main":     w.hasMain,
		"parse_errors": int64(w.errors),
		"shared_state": shared,
	}
	f.ParseErrors = w.errors
	f.Sites = w.sites
	indexer.MarkRoutes(&f, w.handlers)
	// Rust releases on drop, so every acquisition is released on all paths.
	indexer.AnnotateExitPaths(&f, false, true)
	indexer.AnnotateService(&f, indexer.RustService)
	indexer.MarkSharedWrites(&f)
	indexer.AnnotateAgents(&f)
	errcheck.Annotate(&f, root, src, Lang)
	spans.Annotate(&f, root, src, Lang)
	return f, nil
}

// --- walker ---

type fnCtx struct {
	name, qual string
	vars       map[string]string
	calls      []any
	strings    []any
	isAsync    bool
	isMethod   bool
	sources    map[string]map[string]any // local name -> the call that produced it
	scope      *indexer.Scope            // single-assignment literal names
}

type walker struct {
	handlers    map[string]map[string]any // handler function name -> route, from .route(...) registrations
	src         []byte
	imports     map[string]string // bound name -> full path
	modules     map[string]bool
	fns         []*fnCtx
	sites       []indexer.Site
	errors      int
	hasMain     bool
	hasTestAttr bool
	loopN       int
	errN        int
	implType    string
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

// --- use declarations ---

// collectUses binds each imported name to its full path. It handles the four
// shapes Rust allows: a plain path, a grouped list, an alias, and a glob,
// which binds nothing because the names it brings in are unknown here.
func (w *walker) collectUses(n *node) {
	if n.Kind() == "use_declaration" {
		if arg := n.ChildByFieldName("argument"); arg != nil {
			w.useTree(arg, "")
		}
		return
	}
	for _, c := range named(n) {
		w.collectUses(c)
	}
}

func (w *walker) useTree(n *node, prefix string) {
	join := func(a, b string) string {
		if a == "" {
			return b
		}
		return a + "::" + b
	}
	switch n.Kind() {
	case "identifier", "crate", "self", "super", "metavariable":
		name := w.text(n)
		full := join(prefix, name)
		w.modules[full] = true
		w.imports[name] = full
	case "scoped_identifier":
		p := w.pathText(n.ChildByFieldName("path"))
		name := w.text(n.ChildByFieldName("name"))
		full := join(join(prefix, p), name)
		w.modules[full] = true
		w.imports[name] = full
	case "scoped_use_list":
		p := w.pathText(n.ChildByFieldName("path"))
		if list := n.ChildByFieldName("list"); list != nil {
			for _, c := range named(list) {
				w.useTree(c, join(prefix, p))
			}
		}
	case "use_list":
		for _, c := range named(n) {
			w.useTree(c, prefix)
		}
	case "use_as_clause":
		p := w.pathText(n.ChildByFieldName("path"))
		alias := w.text(n.ChildByFieldName("alias"))
		full := join(prefix, p)
		w.modules[full] = true
		if alias != "" && alias != "_" {
			w.imports[alias] = full
		}
	case "use_wildcard":
		// `use foo::*` binds names this indexer cannot know; record the module
		// so scope pre-filtering still sees the dependency.
		if len(named(n)) > 0 {
			w.modules[w.pathText(named(n)[0])] = true
		}
	}
}

// pathText renders a path node as "a::b::c".
func (w *walker) pathText(n *node) string {
	if n == nil {
		return ""
	}
	switch n.Kind() {
	case "scoped_identifier", "scoped_type_identifier":
		p := w.pathText(n.ChildByFieldName("path"))
		name := w.text(n.ChildByFieldName("name"))
		if p == "" {
			return name
		}
		return p + "::" + name
	default:
		return w.text(n)
	}
}

// resolve returns the full path an expression refers to, and whether its base
// was resolved through a `use` or a tracked local binding.
func (w *walker) resolve(n *node) (string, bool) {
	if n == nil {
		return "", false
	}
	switch n.Kind() {
	case "identifier", "type_identifier", "field_identifier", "primitive_type":
		name := w.text(n)
		for i := len(w.fns) - 1; i >= 0; i-- {
			if t, ok := w.fns[i].vars[name]; ok {
				return t, true
			}
		}
		if p, ok := w.imports[name]; ok {
			return p, true
		}
		if name == "self" && w.implType != "" {
			return w.implType, true
		}
		return name, false
	case "scoped_identifier", "scoped_type_identifier":
		base, ok := w.resolve(n.ChildByFieldName("path"))
		return base + "::" + w.text(n.ChildByFieldName("name")), ok
	case "field_expression":
		base, ok := w.resolve(n.ChildByFieldName("value"))
		return base + "::" + w.text(n.ChildByFieldName("field")), ok
	case "call_expression":
		return w.resolve(n.ChildByFieldName("function"))
	case "generic_function":
		return w.resolve(n.ChildByFieldName("function"))
	case "generic_type":
		return w.resolve(n.ChildByFieldName("type"))
	case "await_expression", "try_expression", "parenthesized_expression",
		"reference_expression", "unary_expression":
		if c := n.NamedChild(0); c != nil {
			return w.resolve(c)
		}
	case "reference_type":
		return w.resolve(n.ChildByFieldName("type"))
	case "struct_expression":
		return w.resolve(n.ChildByFieldName("name"))
	}
	return "", false
}

// --- traversal ---

func (w *walker) visit(n *node) {
	switch n.Kind() {
	case "function_item":
		w.function(n)
		return
	case "impl_item":
		prev := w.implType
		if t, _ := w.resolve(n.ChildByFieldName("type")); t != "" {
			w.implType = t
		}
		for _, c := range named(n) {
			w.visit(c)
		}
		w.implType = prev
		return
	case "attribute_item":
		if strings.Contains(w.text(n), "test") {
			w.hasTestAttr = true
		}
		return
	case "loop_expression", "while_expression", "for_expression":
		w.loop(n)
		return
	case "match_expression":
		w.match(n)
		return
	case "if_expression":
		if w.ifLetErr(n) {
			return
		}
		w.ifNone(n)
	case "call_expression", "macro_invocation":
		w.call(n)
	case "let_declaration":
		w.let(n)
	case "string_literal", "raw_string_literal":
		w.stringLit(n)
	}
	for _, c := range named(n) {
		w.visit(c)
	}
}

func (w *walker) function(n *node) {
	name := w.text(n.ChildByFieldName("name"))
	qual := name
	isMethod := w.implType != ""
	if isMethod {
		qual = lastSeg(w.implType) + "::" + name
	}
	if name == "main" {
		w.hasMain = true
	}
	// `async` arrives as an unnamed function_modifiers child, not a field.
	isAsync := false
	for _, c := range named(n) {
		if c.Kind() == "function_modifiers" && strings.Contains(w.text(c), "async") {
			isAsync = true
		}
	}

	ctx := &fnCtx{name: name, qual: qual, isAsync: isAsync, isMethod: isMethod,
		vars: map[string]string{}, sources: map[string]map[string]any{}}
	var params []any
	if ps := n.ChildByFieldName("parameters"); ps != nil {
		for _, p := range named(ps) {
			switch p.Kind() {
			case "self_parameter":
				params = append(params, "self")
				continue
			case "parameter":
			default:
				continue
			}
			pn := w.text(p.ChildByFieldName("pattern"))
			params = append(params, pn)
			if t, ok := w.resolve(p.ChildByFieldName("type")); ok && t != "" {
				ctx.vars[pn] = t
			}
		}
	}
	ctx.scope = w.scanScope(n.ChildByFieldName("body"), params)
	w.fns = append(w.fns, ctx)
	if body := n.ChildByFieldName("body"); body != nil {
		for _, c := range named(body) {
			w.visit(c)
		}
	}
	w.fns = w.fns[:len(w.fns)-1]

	attrs, route := w.attributes(n)
	ex := w.exits(n.ChildByFieldName("body"))
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteFunction, Line: int(n.Row()) + 1, EndLine: int(n.EndRow()) + 1,
		Col: int(n.Col()) + 1, Symbol: qual,
		Facts: map[string]any{
			"name": name, "qualname": qual, "async": isAsync, "is_method": isMethod,
			"decorators": orEmpty(attrs), "params": orEmpty(params),
			"exits": orEmpty(ex.Exits), "finally": []any{},
			"calls": orEmpty(ctx.calls), "defers": []any{},
			"route": route,
		},
	})
}

func lastSeg(s string) string {
	if i := strings.LastIndex(s, "::"); i >= 0 {
		return s[i+2:]
	}
	return s
}

// let tracks `let c = Client::new()` so a later `c.send()` resolves, and
// records `let _ = fallible()` as a discarded result.
func (w *walker) let(n *node) {
	pat, val := n.ChildByFieldName("pattern"), n.ChildByFieldName("value")
	if pat == nil || val == nil {
		return
	}
	if alt := n.ChildByFieldName("alternative"); alt != nil && pat.Kind() == "tuple_struct_pattern" &&
		strings.HasSuffix(w.text(pat.ChildByFieldName("type")), "Some") {
		// let Some(v) = x else { ... }: the else block runs when x is None.
		w.addIfNone(n, alt, w.text(val), "let_else", w.sourceOf(val))
	}
	name := w.text(pat)
	if name == "_" || pat.Kind() != "identifier" {
		return
	}
	w.fn().sources[name] = w.sourceOf(val)
	if t, ok := w.resolve(val); ok && t != "" {
		// A constructor call yields the type it is called on, so strip the
		// trailing associated-function name: Client::new -> Client.
		w.fn().vars[name] = ctorType(t)
	} else {
		delete(w.fn().vars, name)
	}
}

// ctorType maps an associated-function path to the type it builds, for the
// conventional constructor names.
func ctorType(path string) string {
	for _, ctor := range []string{"::new", "::default", "::build", "::create", "::connect", "::open"} {
		if strings.HasSuffix(path, ctor) {
			return strings.TrimSuffix(path, ctor)
		}
	}
	return path
}

// --- calls ---

func (w *walker) call(n *node) {
	isMacro := n.Kind() == "macro_invocation"
	var fnNode *node
	if isMacro {
		fnNode = n.ChildByFieldName("macro")
	} else {
		fnNode = n.ChildByFieldName("function")
	}
	callee, resolved := w.resolve(fnNode)
	if isMacro {
		callee += "!"
	}
	if callee == "" {
		return
	}
	name := lastSeg(strings.TrimSuffix(callee, "!"))
	if fnNode != nil && fnNode.Kind() == "field_expression" {
		name = w.text(fnNode.ChildByFieldName("field"))
	}
	recv := ""
	if fnNode != nil && fnNode.Kind() == "field_expression" {
		recv = w.text(fnNode.ChildByFieldName("value"))
	}
	nargs := int64(0)
	argTexts := []any{}
	argValues := map[string]any{}
	argVars := map[string]any{}
	if args := n.ChildByFieldName("arguments"); args != nil && !isMacro {
		for _, a := range named(args) {
			if a.Kind() == "comment" {
				continue
			}
			if v, ok := w.literal(a); ok {
				argValues[strconv.FormatInt(nargs, 10)] = v
			} else if v, ok := w.constValue(a); ok {
				argValues[strconv.FormatInt(nargs, 10)] = v
				argVars[strconv.FormatInt(nargs, 10)] = w.text(a)
			}
			argTexts = append(argTexts, w.text(a))
			nargs++
		}
	} else if args := n.ChildByFieldName("arguments"); args != nil {
		for _, a := range named(args) {
			if a.Kind() != "comment" {
				nargs++
			}
		}
	}
	chain, awaited, propagates := w.chainOf(n)
	// A chained call's call_expression starts at the head of the chain, so the
	// site is anchored on the method name instead: in
	// `c.get(..).send().await.unwrap_or_default()` the finding belongs on the
	// unwrap_or_default line, not on the line `c` appears.
	row, col := int(n.Row())+1, int(n.Col())+1
	if fnNode != nil && fnNode.Kind() == "field_expression" {
		if f := fnNode.ChildByFieldName("field"); f != nil {
			row, col = int(f.Row())+1, int(f.Col())+1
		}
	}

	w.fn().calls = append(w.fn().calls, map[string]any{"callee": callee, "name": name, "receiver": recv})
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteCall, Line: row, EndLine: int(n.EndRow()) + 1,
		Col: col, Symbol: w.fn().qual,
		Facts: map[string]any{
			"callee": callee, "resolved": resolved, "name": name,
			"receiver": recv, "receiver_type": w.receiverType(fnNode),
			"kwargs": []any{}, "kwarg": map[string]any{}, "nargs": nargs,
			"args": argTexts, "arg_values": argValues, "kwarg_values": map[string]any{},
			"arg_vars": argVars, "kwarg_vars": map[string]any{},
			"has_kwargs_splat": false, "has_args_splat": false,
			"is_decorator": false, "is_new": name == "new",
			"is_macro": isMacro,
			"in_try":   w.errN > 0, "awaited": awaited, "propagates": propagates,
			"in_async":    w.fn().isAsync,
			"chain":       orEmpty(chain),
			"loop_depth":  int64(w.loopN),
			"fn_defers":   []any{},
			"line":        int64(row),
			"assigned_to": w.assignedTo(n),
			"discarded":   w.discarded(n),
		},
	})
	if isMacro {
		if lvl := rustLogLevel(callee); lvl != "" {
			if msg, ok := w.macroString(n); ok {
				w.sites = append(w.sites, indexer.Site{
					Kind: indexer.SiteLog, Line: row, EndLine: int(n.EndRow()) + 1, Col: col, Symbol: w.fn().qual,
					Facts: map[string]any{"level": lvl, "template": msg, "logger": strings.TrimSuffix(callee, "!"), "in_except": w.errN > 0},
				})
			}
		}
	}
	if name == "route" && !isMacro {
		if path, ok := argValues["0"].(string); ok && strings.HasPrefix(path, "/") {
			if args := n.ChildByFieldName("arguments"); args != nil && len(named(args)) >= 2 {
				w.routeHandlers(named(args)[1], path)
			}
		}
	}
	if pat, ok := argValues["0"].(string); ok && rustRegexCall(callee) {
		eng := indexer.RegexLinear
		if strings.Contains(callee, "fancy_regex") {
			eng = indexer.RegexBacktracking
		}
		w.sites = append(w.sites, indexer.Site{
			Kind: indexer.SiteRegex, Line: row, EndLine: int(n.EndRow()) + 1,
			Col: col, Symbol: w.fn().qual,
			Facts: indexer.RegexFacts(pat, eng, callee, map[string]any{
				"function": w.fn().qual, "in_async": w.fn().isAsync,
				"loop_depth": int64(w.loopN), "in_function": w.fn().qual != "",
			}),
		})
	}
}

var (
	rustRouteAttr = regexp.MustCompile(`^#\[\s*(?:[a-z_]+::)*(get|post|put|delete|patch|head|options|route)\s*\(\s*"([^"]*)"`)
	rustMethodFns = map[string]bool{"get": true, "post": true, "put": true, "delete": true, "patch": true, "head": true, "options": true, "any": true, "on": true, "to": true, "get_service": true, "post_service": true}
	rustLogMacro  = map[string]string{"trace": "debug", "debug": "debug", "info": "info", "warn": "warning", "error": "error"}
)

// attributes returns a function's attribute texts and, for a route
// attribute such as #[get("/orders")], its route.
func (w *walker) attributes(fn *node) ([]any, map[string]any) {
	p := fn.Parent()
	if p == nil {
		return nil, nil
	}
	kids := named(p)
	idx := -1
	for i, k := range kids {
		if k.StartByte() == fn.StartByte() && k.Kind() == fn.Kind() {
			idx = i
		}
	}
	var attrs []any
	var route map[string]any
	for i := idx - 1; i >= 0; i-- {
		k := kids[i]
		if k.Kind() == "line_comment" || k.Kind() == "block_comment" {
			continue
		}
		if k.Kind() != "attribute_item" {
			break
		}
		t := w.text(k)
		attrs = append(attrs, map[string]any{"name": strings.Trim(strings.SplitN(strings.TrimPrefix(t, "#["), "(", 2)[0], " ]"), "text": t})
		if m := rustRouteAttr.FindStringSubmatch(t); m != nil && route == nil {
			method := strings.ToUpper(m[1])
			if method == "ROUTE" {
				method = ""
			}
			route = map[string]any{"method": method, "path": m[2], "framework": ""}
		}
	}
	return attrs, route
}

// routeHandlers records the handler functions named in an axum or actix
// route: .route("/p", get(list).post(create)), .route("/p", web::get().to(h)).
func (w *walker) routeHandlers(n *node, path string) {
	var walk func(*node)
	walk = func(x *node) {
		if x.Kind() == "call_expression" {
			fn := x.ChildByFieldName("function")
			name := ""
			if fn != nil {
				switch fn.Kind() {
				case "field_expression":
					name = w.text(fn.ChildByFieldName("field"))
				default:
					name = lastSeg(w.text(fn))
				}
			}
			if rustMethodFns[name] {
				method := strings.ToUpper(name)
				if name == "to" || name == "any" || name == "on" || strings.HasSuffix(name, "_service") {
					method = ""
				}
				if args := x.ChildByFieldName("arguments"); args != nil {
					for _, a := range named(args) {
						if a.Kind() == "identifier" || a.Kind() == "scoped_identifier" {
							w.handlers[lastSeg(w.text(a))] = map[string]any{"method": method, "path": path, "framework": ""}
						}
					}
				}
			}
		}
		for _, c := range named(x) {
			walk(c)
		}
	}
	walk(n)
}

// rustLogLevel returns the level of a log or tracing macro: info!,
// log::warn!, tracing::error!.
func rustLogLevel(callee string) string {
	c := strings.TrimSuffix(callee, "!")
	base := lastSeg(c)
	lvl, ok := rustLogMacro[base]
	if !ok {
		return ""
	}
	if c == base || strings.HasPrefix(c, "log::") || strings.HasPrefix(c, "tracing::") {
		return lvl
	}
	return ""
}

// macroString returns the first string literal among a macro's tokens: the
// format string of info!("..."), after any tracing fields.
func (w *walker) macroString(n *node) (string, bool) {
	var found string
	ok := false
	var walk func(*node)
	walk = func(x *node) {
		if ok {
			return
		}
		if x.Kind() == "string_literal" || x.Kind() == "raw_string_literal" {
			if v, isLit := w.literal(x); isLit {
				found, _ = v.(string)
				ok = true
				return
			}
		}
		for _, c := range named(x) {
			walk(c)
		}
	}
	for _, c := range named(n) {
		if c.Kind() == "token_tree" {
			walk(c)
		}
	}
	return found, ok
}

// sourceOf describes the call a local value came from.
func (w *walker) sourceOf(n *node) map[string]any {
	for n != nil && (n.Kind() == "await_expression" || n.Kind() == "try_expression" || n.Kind() == "parenthesized_expression" || n.Kind() == "reference_expression") && n.NamedChild(0) != nil {
		n = n.NamedChild(0)
	}
	if n == nil || n.Kind() != "call_expression" {
		return nil
	}
	fn := n.ChildByFieldName("function")
	callee, _ := w.resolve(fn)
	name, recv := lastSeg(callee), ""
	if fn != nil && fn.Kind() == "field_expression" {
		name = w.text(fn.ChildByFieldName("field"))
		recv = w.text(fn.ChildByFieldName("value"))
	}
	_, awaited, _ := w.chainOf(n)
	return map[string]any{"kind": "call", "callee": callee, "name": name, "receiver": recv, "receiver_type": w.receiverType(fn), "awaited": awaited}
}

// ifNone records `if x.is_none() {`, `if let None = x {` and `if x == None {`
// as if_none sites.
func (w *walker) ifNone(n *node) {
	cond, body := n.ChildByFieldName("condition"), n.ChildByFieldName("consequence")
	if cond == nil || body == nil {
		return
	}
	v := ""
	switch cond.Kind() {
	case "call_expression":
		if fn := cond.ChildByFieldName("function"); fn != nil && fn.Kind() == "field_expression" && w.text(fn.ChildByFieldName("field")) == "is_none" {
			v = w.text(fn.ChildByFieldName("value"))
		}
	case "let_condition":
		if p := cond.ChildByFieldName("pattern"); p != nil && w.text(p) == "None" {
			v = w.text(cond.ChildByFieldName("value"))
		}
	case "binary_expression":
		l, r := cond.ChildByFieldName("left"), cond.ChildByFieldName("right")
		if l != nil && r != nil && strings.Contains(w.text(cond), "==") && w.text(r) == "None" {
			v = w.text(l)
		}
	}
	if v == "" {
		return
	}
	w.addIfNone(n, body, v, "is_none", w.fn().sources[v])
}

func (w *walker) addIfNone(at, body *node, v, kind string, src map[string]any) {
	var bodyCalls []any
	var walk func(*node)
	walk = func(x *node) {
		if x.Kind() == "call_expression" || x.Kind() == "macro_invocation" {
			f := x.ChildByFieldName("function")
			if f == nil {
				f = x.ChildByFieldName("macro")
			}
			callee, _ := w.resolve(f)
			bodyCalls = append(bodyCalls, map[string]any{"callee": callee, "name": lastSeg(callee), "receiver": ""})
		}
		if x.Kind() == "closure_expression" {
			return
		}
		for _, c := range named(x) {
			walk(c)
		}
	}
	walk(body)
	if src == nil {
		src = map[string]any{}
	}
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteIfNone, Line: int(at.Row()) + 1, EndLine: int(at.EndRow()) + 1,
		Col: int(at.Col()) + 1, Symbol: w.fn().qual,
		Facts: map[string]any{
			"var": v, "check": kind, "source": src, "body_calls": orEmpty(bodyCalls),
			"function_calls": orEmpty(w.fn().calls), "in_async": w.fn().isAsync, "loop_depth": int64(w.loopN),
		},
	})
}

// rustRegexCall reports whether a callee builds a regex from its first
// argument: Regex::new, RegexBuilder::new or RegexSet::new, from the regex
// crate (linear time) or fancy_regex (backtracking).
func rustRegexCall(callee string) bool {
	for _, s := range []string{"Regex::new", "RegexBuilder::new", "RegexSet::new", "bytes::Regex::new"} {
		if callee == s || strings.HasSuffix(callee, "::"+s) {
			return true
		}
	}
	return false
}

// sharedState finds `static mut` items — the only shared mutable state Rust
// lets safe-looking code reach without a lock — and records writes to them.
// Statics holding a Mutex, RwLock or atomic are synchronised by type.
func (w *walker) sharedState(root *node) []any {
	state := []any{}
	statics := map[string]bool{}
	var find func(n *node)
	find = func(n *node) {
		if n.Kind() == "static_item" {
			mut := false
			for _, c := range named(n) {
				if c.Kind() == "mutable_specifier" {
					mut = true
				}
			}
			if nm := n.ChildByFieldName("name"); nm != nil && mut {
				statics[w.text(nm)] = true
				kind := indexer.MutableKind(w.text(n.ChildByFieldName("value")))
				if kind == "" {
					kind = "object"
					if regexp.MustCompile(`^(u|i)(8|16|32|64|128|size)$|^f(32|64)$`).MatchString(w.text(n.ChildByFieldName("type"))) {
						kind = "counter"
					}
				}
				state = append(state, map[string]any{"name": w.text(nm), "kind": kind, "scope": "static", "line": int64(int(nm.Row()) + 1)})
			}
			return
		}
		for _, c := range named(n) {
			find(c)
		}
	}
	find(root)
	if len(statics) == 0 {
		return state
	}
	add := func(at *node, name, op string) {
		w.sites = append(w.sites, indexer.Site{Kind: indexer.SiteSharedWrite, Line: int(at.Row()) + 1, EndLine: int(at.EndRow()) + 1,
			Col: int(at.Col()) + 1, Facts: map[string]any{"var": name, "scope": "static", "op": op, "under_lock": false}})
	}
	var walk func(n *node, inFn bool)
	walk = func(n *node, inFn bool) {
		if n.Kind() == "function_item" {
			inFn = true
		}
		if inFn {
			switch n.Kind() {
			case "assignment_expression", "compound_assignment_expr":
				if l := n.ChildByFieldName("left"); l != nil {
					base := l
					for base.Kind() == "index_expression" || base.Kind() == "field_expression" {
						if c := base.NamedChild(0); c != nil {
							base = c
						} else {
							break
						}
					}
					if statics[w.text(base)] {
						op := "assign"
						if n.Kind() == "compound_assignment_expr" {
							op = "augmented"
						} else if l.Kind() == "index_expression" {
							op = "subscript"
						}
						add(n, w.text(base), op)
					}
				}
			case "call_expression":
				if f := n.ChildByFieldName("function"); f != nil && f.Kind() == "field_expression" {
					if statics[w.text(f.ChildByFieldName("value"))] && regexp.MustCompile(`^(push|insert|remove|clear|extend|pop|retain|truncate|entry)$`).MatchString(w.text(f.ChildByFieldName("field"))) {
						add(n, w.text(f.ChildByFieldName("value")), "method")
					}
				}
			}
		}
		for _, c := range named(n) {
			walk(c, inFn)
		}
	}
	walk(root, false)
	return state
}

// assignedTo returns the variable a call's result is bound to:
// `let conn = pool.get().await?;` gives conn.
func (w *walker) assignedTo(call *node) string {
	cur := call
	p := cur.Parent()
	for p != nil && (p.Kind() == "await_expression" || p.Kind() == "try_expression") {
		cur, p = p, p.Parent()
	}
	if p == nil || p.Kind() != "let_declaration" {
		return ""
	}
	if v := p.ChildByFieldName("value"); v == nil || v.StartByte() != cur.StartByte() {
		return ""
	}
	if pat := p.ChildByFieldName("pattern"); pat != nil && pat.Kind() == "identifier" {
		return w.text(pat)
	}
	return ""
}

// discarded says the call's value (after any .await or ?) is thrown away: a
// statement on its own, or `let _ = ...`. A value returned, stored, passed
// on or matched is not discarded.
func (w *walker) discarded(call *node) bool {
	cur := call
	p := cur.Parent()
	for p != nil && (p.Kind() == "await_expression" || p.Kind() == "try_expression") {
		cur, p = p, p.Parent()
	}
	if p == nil {
		return false
	}
	switch p.Kind() {
	case "expression_statement":
		return true
	case "let_declaration":
		if v := p.ChildByFieldName("value"); v == nil || v.StartByte() != cur.StartByte() {
			return false
		}
		pat := p.ChildByFieldName("pattern")
		return pat != nil && w.text(pat) == "_"
	}
	return false
}

// exits lists a function body's returns, `?` propagations and panics.
func (w *walker) exits(body *node) indexer.ExitFacts {
	var e indexer.ExitFacts
	if body == nil {
		return e
	}
	var walk func(n *node)
	walk = func(n *node) {
		switch n.Kind() {
		case "closure_expression", "function_item":
			if n != body {
				return
			}
		case "return_expression":
			e.Exit(int(n.Row())+1, "return")
		case "try_expression":
			e.Exit(int(n.EndRow())+1, "propagate")
		case "macro_invocation":
			if m := n.ChildByFieldName("macro"); m != nil {
				switch strings.TrimPrefix(w.text(m), "std::") {
				case "panic", "unreachable", "todo", "unimplemented":
					e.Exit(int(n.Row())+1, "panic")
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

// constValue resolves an identifier to the literal it was bound to, when the
// innermost scope binds it once, immutably (let without mut, const, or a
// static that is not mut).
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

// scanScope records the names a function body (or the crate file) binds.
// Shadowing (`let x = 1; let x = 2;`) counts as two bindings, so the name is
// not resolved.
func (w *walker) scanScope(body *node, params []any) *indexer.Scope {
	s := indexer.NewScope()
	for _, p := range params {
		if ps, ok := p.(string); ok {
			s.Bind(ps)
		}
	}
	if body == nil {
		return s
	}
	var bindAll func(t *node)
	bindAll = func(t *node) {
		if t == nil {
			return
		}
		if t.Kind() == "identifier" {
			s.Bind(w.text(t))
			return
		}
		for _, c := range named(t) {
			bindAll(c)
		}
	}
	isMut := func(n *node) bool {
		for _, c := range named(n) {
			if c.Kind() == "mutable_specifier" {
				return true
			}
		}
		return false
	}
	var walk func(n *node)
	walk = func(n *node) {
		switch n.Kind() {
		case "function_item":
			if n != body {
				if nm := n.ChildByFieldName("name"); nm != nil {
					s.Bind(w.text(nm))
				}
				return
			}
		case "let_declaration":
			pat, val := n.ChildByFieldName("pattern"), n.ChildByFieldName("value")
			if pat != nil && pat.Kind() == "identifier" && !isMut(n) {
				if v, ok := w.literal(val); ok {
					s.BindLiteral(w.text(pat), v)
				} else {
					s.Bind(w.text(pat))
				}
			} else {
				bindAll(pat)
			}
		case "const_item", "static_item":
			nm, val := n.ChildByFieldName("name"), n.ChildByFieldName("value")
			if nm != nil {
				if v, ok := w.literal(val); ok && !isMut(n) {
					s.BindLiteral(w.text(nm), v)
				} else {
					s.Bind(w.text(nm))
				}
			}
		case "for_expression":
			bindAll(n.ChildByFieldName("pattern"))
		case "closure_parameters", "match_pattern", "let_condition":
			bindAll(n)
		case "assignment_expression", "compound_assignment_expr":
			if l := n.ChildByFieldName("left"); l != nil && l.Kind() == "identifier" {
				s.Bind(w.text(l))
			}
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return s
}

// literal returns the value of a Rust literal: an integer or float (suffixes
// such as 30u64 allowed), a string or raw string, or a boolean.
func (w *walker) literal(n *node) (any, bool) {
	if n == nil {
		return nil, false
	}
	switch n.Kind() {
	case "integer_literal", "float_literal":
		return indexer.ParseNumber(w.text(n))
	case "negative_literal":
		if v, ok := indexer.ParseNumber(w.text(n)); ok {
			return v, true
		}
	case "unary_expression":
		if t := w.text(n); strings.HasPrefix(t, "-") {
			if v, ok := w.literal(n.NamedChild(0)); ok {
				switch x := v.(type) {
				case int64:
					return -x, true
				case float64:
					return -x, true
				}
			}
		}
	case "boolean_literal":
		return w.text(n) == "true", true
	case "string_literal":
		var b strings.Builder
		for _, c := range named(n) {
			switch c.Kind() {
			case "string_content":
				b.WriteString(w.text(c))
			case "escape_sequence":
				if s, err := strconv.Unquote(`"` + w.text(c) + `"`); err == nil {
					b.WriteString(s)
				} else {
					b.WriteString(w.text(c))
				}
			}
		}
		return b.String(), true
	case "raw_string_literal":
		t := w.text(n)
		if i, j := strings.IndexByte(t, '"'), strings.LastIndexByte(t, '"'); i >= 0 && j > i {
			return t[i+1 : j], true
		}
	}
	return nil, false
}

func (w *walker) receiverType(fnNode *node) string {
	if fnNode == nil || fnNode.Kind() != "field_expression" {
		return ""
	}
	t, _ := w.resolve(fnNode.ChildByFieldName("value"))
	return t
}

// chainOf returns the method names of the builder chain a call belongs to,
// and whether that chain is awaited or propagated with `?`. The chain is read
// from the outermost expression still part of it, so every call in
// `Client::builder().timeout(d).build()` sees the whole chain.
func (w *walker) chainOf(call *node) (chain []any, awaited, propagates bool) {
	top := call
	for p := top.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case "field_expression", "call_expression", "generic_function":
			top = p
		case "await_expression":
			awaited, top = true, p
		case "try_expression":
			propagates, top = true, p
		default:
			p = nil
		}
		if p == nil {
			break
		}
	}
	var walk func(n *node)
	walk = func(n *node) {
		if n.Kind() == "field_expression" {
			if f := n.ChildByFieldName("field"); f != nil {
				chain = append(chain, w.text(f))
			}
		}
		if n.Kind() == "scoped_identifier" {
			chain = append(chain, w.text(n.ChildByFieldName("name")))
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(top)
	return chain, awaited, propagates
}

// --- error handling ---

// match records each `Err(..)` arm of a match as an except site.
func (w *walker) match(n *node) {
	val := n.ChildByFieldName("value")
	if val != nil {
		w.visit(val)
	}
	body := n.ChildByFieldName("body")
	if body == nil {
		return
	}
	for _, arm := range named(body) {
		if arm.Kind() != "match_arm" {
			continue
		}
		pat := arm.ChildByFieldName("pattern")
		armVal := arm.ChildByFieldName("value")
		if pat == nil || armVal == nil {
			continue
		}
		if !isErrPattern(w.text(pat)) {
			w.visit(armVal)
			continue
		}
		w.errSite(arm, pat, armVal)
	}
}

// ifLetErr records `if let Err(e) = x { ... }` as an except site. It returns
// true when it handled the node.
func (w *walker) ifLetErr(n *node) bool {
	cond := n.ChildByFieldName("condition")
	if cond == nil || cond.Kind() != "let_condition" {
		return false
	}
	pat := cond.ChildByFieldName("pattern")
	if pat == nil || !isErrPattern(w.text(pat)) {
		return false
	}
	body := n.ChildByFieldName("consequence")
	if body == nil {
		return false
	}
	if v := cond.ChildByFieldName("value"); v != nil {
		w.visit(v)
	}
	w.errSite(n, pat, body)
	for _, c := range n.Kids() {
		if c.Field() == "alternative" {
			w.visit(c)
		}
	}
	return true
}

// isErrPattern reports whether a match pattern is Result's Err: Err(..),
// Err(_) | ..., or a bare Err, but not ErrorKind::Empty(_) or any other name
// that merely starts with "Err".
func isErrPattern(p string) bool {
	p = strings.TrimSpace(p)
	if !strings.HasPrefix(p, "Err") {
		return false
	}
	rest := strings.TrimLeft(p[3:], " \t")
	return rest == "" || rest[0] == '(' || rest[0] == '|'
}

// errSite emits the except site for an Err pattern and its block.
func (w *walker) errSite(site, pat, body *node) {
	w.errN++
	start := len(w.sites)
	var stmts int
	var comments []any
	var hasReturn, returnsErr, hasContinue, hasBreak, hasPanic bool
	// A match arm's body is often a single expression rather than a block
	// ("Err(e) => return Err(e)"), so the arm itself is the only statement.
	parts := named(body)
	if body.Kind() != "block" {
		parts = []*node{body}
	}
	for _, c := range parts {
		switch c.Kind() {
		case "comment", "line_comment", "block_comment":
			comments = append(comments, strings.TrimSpace(w.text(c)))
			continue
		}
		txt := w.text(c)
		if strings.Contains(txt, "return") {
			hasReturn = true
			if strings.Contains(txt, "Err") {
				returnsErr = true
			}
		}
		if strings.Contains(txt, "continue") {
			hasContinue = true
		}
		if strings.Contains(txt, "break") {
			hasBreak = true
		}
		if strings.Contains(txt, "panic!") || strings.Contains(txt, ".unwrap()") ||
			strings.Contains(txt, "unreachable!") {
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
	alias, types := errBinding(w.text(pat))
	// `?` inside the block also hands the error onward.
	if strings.Contains(w.text(body), "?") {
		returnsErr = true
	}
	w.sites = append(w.sites, indexer.Site{
		Kind: indexer.SiteExcept, Line: int(site.Row()) + 1, EndLine: int(site.EndRow()) + 1,
		Col: int(site.Col()) + 1, Symbol: w.fn().qual,
		Facts: map[string]any{
			"types": orEmpty(types), "bare": alias == "_" || alias == "",
			"broad": len(types) == 0,
			"alias": alias, "uses_alias": alias != "" && alias != "_" &&
				strings.Contains(w.text(body), alias),
			"only_pass": stmts == 0, "statements": int64(stmts),
			"raises": returnsErr || hasPanic, "returns": hasReturn,
			"return_kinds": []any{}, "continues": hasContinue, "breaks": hasBreak,
			"calls": orEmpty(calls), "comments": orEmpty(comments),
		},
	})
}

// errBinding reads the binding and any named type out of an Err pattern:
// "Err(e)" binds e with no type, "Err(reqwest::Error::Timeout)" names a type.
func errBinding(pat string) (string, []any) {
	inner := strings.TrimSpace(pat)
	inner = strings.TrimPrefix(inner, "Err")
	inner = strings.TrimSpace(inner)
	inner = strings.TrimPrefix(inner, "(")
	inner = strings.TrimSuffix(inner, ")")
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return "", nil
	}
	if strings.Contains(inner, "::") || strings.Contains(inner, "(") {
		return "", []any{inner}
	}
	return inner, nil
}

// --- loops ---

func (w *walker) loop(n *node) {
	infinite := n.Kind() == "loop_expression"
	iterCall, v := "", ""
	switch n.Kind() {
	case "for_expression":
		v = w.text(n.ChildByFieldName("pattern"))
		if val := n.ChildByFieldName("value"); val != nil {
			if c, _ := w.resolve(val); c != "" {
				iterCall = c
			}
		}
	case "while_expression":
		if c := n.ChildByFieldName("condition"); c != nil && strings.TrimSpace(w.text(c)) == "true" {
			infinite = true
		}
	}
	w.loopN++
	start := len(w.sites)
	if body := n.ChildByFieldName("body"); body != nil {
		for _, c := range named(body) {
			w.visit(c)
		}
	}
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
			"in_async": w.fn().isAsync, "loop_depth": int64(w.loopN),
			"try_exits": false, "handlers": []any{},
			"fn_names": []any{}, "fn_strings": orEmpty(w.fn().strings),
		},
	})
}

// --- strings ---

func (w *walker) stringLit(n *node) {
	txt := strings.Trim(w.text(n), "\"r#")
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
