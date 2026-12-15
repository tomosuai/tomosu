// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package javascript indexes JavaScript and TypeScript source with tree-sitter.
//
// It records the same neutral facts as the Python indexer — calls, error
// handlers, loops, functions, SQL strings and log statements — so a check
// reads the same field names whatever the language. Names are resolved
// through imports, `require` calls and simple local assignments, so
// `ax.get(...)` after `import ax from "axios"` is reported as `axios.get`,
// and `c.query(...)` after `const c = new Client()` as `pg.Client.query`.
// JavaScript is dynamic, so resolution is best effort and says so
// (`resolved: false`).
//
// Where JavaScript has no equivalent of a Python construct the fact is still
// present with a neutral value, so one condition can serve both languages:
// a call's `kwargs` are the keys of its options object (the last object
// literal argument), and a `catch` clause is always `broad`, because
// JavaScript cannot catch by type.
package javascript

import (
	"errors"
	"github.com/tomosuai/tomosu/engine/indexer/errcheck"
	"github.com/tomosuai/tomosu/engine/indexer/spans"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tsjs "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/tsnode"
)

func init() {
	indexer.Register(LangJS, func() indexer.Language { return New(LangJS) })
	indexer.Register(LangTS, func() indexer.Language { return New(LangTS) })
}

// Language names, as a check's scope.languages names them.
const (
	LangJS = "javascript"
	LangTS = "typescript"
)

// Limits on what facts may carry, so an index never holds large source text.
const (
	maxFrag    = 120 // argument expressions, receivers
	maxString  = 300 // SQL and first-string arguments
	maxList    = 200 // entries in any list fact
	maxFileLen = 2 << 20
)

type node = tsnode.Node

// Indexer indexes JavaScript or TypeScript. Not safe for concurrent use.
//
// TypeScript and TSX are separate grammars, and JSX is part of the JavaScript
// one, so parsers are built on first use for the grammar a file needs.
type Indexer struct {
	lang    string
	parsers map[string]*parser
}

type parser struct {
	p     *sitter.Parser
	kinds *tsnode.KindTable
}

// New returns an indexer for "javascript" or "typescript".
func New(lang string) *Indexer {
	return &Indexer{lang: lang, parsers: map[string]*parser{}}
}

// Name implements indexer.Language.
func (ix *Indexer) Name() string { return ix.lang }

// Extensions implements indexer.Language.
func (ix *Indexer) Extensions() []string {
	if ix.lang == LangTS {
		return []string{".ts", ".tsx", ".mts", ".cts"}
	}
	return []string{".js", ".jsx", ".mjs", ".cjs"}
}

// Close implements indexer.Language.
func (ix *Indexer) Close() {
	for _, pr := range ix.parsers {
		pr.p.Close()
	}
	ix.parsers = map[string]*parser{}
}

// ErrTooLarge is returned for files the indexer skips by size.
var ErrTooLarge = errors.New("file too large to index")

// ErrMinified is returned for build output: a bundle parses perfectly well and
// produces findings in code nobody wrote and nobody can edit.
var ErrMinified = errors.New("minified or bundled file, not source")

// maxLine is the longest line ordinary source keeps to. Minified output runs
// everything together, so one very long line is the reliable signal.
const maxLine = 2000

// minified reports whether a file looks like build output, by name or shape.
func minified(p string, src []byte) bool {
	base := strings.ToLower(path.Base(p))
	for _, suffix := range []string{".min.js", ".min.mjs", ".min.cjs", ".bundle.js", ".min.ts"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	longest, start := 0, 0
	for i, b := range src {
		if b == '\n' {
			if i-start > longest {
				longest = i - start
			}
			start = i + 1
		}
	}
	if len(src)-start > longest {
		longest = len(src) - start
	}
	return longest > maxLine
}

// grammar names the grammar a path needs.
func (ix *Indexer) grammar(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".tsx":
		return "tsx"
	case ".ts", ".mts", ".cts":
		return "typescript"
	default:
		return "javascript"
	}
}

func (ix *Indexer) parserFor(g string) (*parser, error) {
	if pr, ok := ix.parsers[g]; ok {
		return pr, nil
	}
	var lang *sitter.Language
	switch g {
	case "typescript":
		lang = sitter.NewLanguage(tsts.LanguageTypescript())
	case "tsx":
		lang = sitter.NewLanguage(tsts.LanguageTSX())
	default:
		lang = sitter.NewLanguage(tsjs.Language())
	}
	p := sitter.NewParser()
	if err := p.SetLanguage(lang); err != nil {
		return nil, errors.New(g + " grammar: " + err.Error())
	}
	pr := &parser{p: p, kinds: tsnode.NewKindTable(lang)}
	ix.parsers[g] = pr
	return pr, nil
}

// Index implements indexer.Language.
func (ix *Indexer) Index(p string, src []byte) (indexer.File, error) {
	f := indexer.File{Path: p, Language: ix.lang, SHA256: indexer.Sum(src), Lines: strings.Count(string(src), "\n") + 1}
	if len(src) > maxFileLen {
		return f, ErrTooLarge
	}
	if minified(p, src) {
		return f, ErrMinified
	}
	pr, err := ix.parserFor(ix.grammar(p))
	if err != nil {
		return f, err
	}
	tree := pr.p.Parse(src, nil)
	if tree == nil {
		return f, errors.New("parser returned no tree")
	}
	root := tsnode.CopyTree(tree, src, pr.kinds)
	tree.Close()

	w := &walker{src: src, lang: ix.lang, imports: map[string]string{}, modules: map[string]bool{},
		routeFns: map[uint]bool{}}
	w.fns = []*fnCtx{{vars: map[string]string{}, clientOpts: map[string][]any{}}}
	w.fns[0].scope = w.scanScope(root, nil)
	w.collectImports(root)
	w.collectDestructured(root)
	w.collectRoutes(root)
	// Before the walk: this marks the exported route handlers, which call
	// sites inside them report as in_route.
	fw := w.framework(root, p)
	w.errors = tsnode.CountErrors(root)
	w.visit(root)
	shared := w.sharedState(root)

	f.Facts = map[string]any{
		"path":         p,
		"language":     ix.lang,
		"imports":      sortedKeys(w.modules),
		"is_test":      indexer.IsTestPath(p),
		"has_main":     false,
		"parse_errors": int64(w.errors),
		"shared_state": shared,
	}
	// Framework facts are added, never substituted: a check that reads only the
	// facts above behaves exactly as before.
	for k, v := range fw {
		f.Facts[k] = v
	}
	for k, v := range fw {
		f.Facts[k] = v
	}
	f.ParseErrors = w.errors
	f.Sites = w.sites
	indexer.AnnotateExitPaths(&f, true, false)
	indexer.FillCallContext(&f)
	indexer.MarkSharedWrites(&f)
	indexer.AnnotateAgents(&f)
	errcheck.Annotate(&f, root, src, ix.lang)
	spans.Annotate(&f, root, src, ix.lang)
	return f, nil
}

type fnCtx struct {
	name, qual string
	async      bool
	route      bool
	vars       map[string]string // local name -> resolved callee or type it came from
	clientOpts map[string][]any  // local name -> options of the client factory call it came from
	strings    []any             // lowercased string literals in the function
	names      []any             // identifiers used in the function
	scope      *indexer.Scope    // single-assignment literal names
}

type walker struct {
	src       []byte
	lang      string
	imports   map[string]string // local alias -> dotted module target
	modules   map[string]bool   // every module specifier seen
	routeFns  map[uint]bool     // start byte of every function that handles a route
	fns       []*fnCtx
	classes   []string
	loopDepth int
	tryDepth  int
	catchDpth int
	errors    int
	sites     []indexer.Site
}

func (w *walker) text(n *node) string {
	if n == nil {
		return ""
	}
	return n.Utf8Text(w.src)
}

var spaces = regexp.MustCompile(`\s+`)

func (w *walker) frag(n *node) string {
	return indexer.Truncate(collapse(w.text(n)), maxFrag)
}

func collapse(s string) string { return strings.TrimSpace(spaces.ReplaceAllString(s, " ")) }

func line(n *node) int { return int(n.Row()) + 1 }

func (w *walker) fn() *fnCtx { return w.fns[len(w.fns)-1] }

func (w *walker) add(kind string, n *node, facts map[string]any) {
	w.sites = append(w.sites, indexer.Site{
		Kind: kind, Line: line(n), EndLine: int(n.EndRow()) + 1, Col: int(n.Col()) + 1,
		Symbol: w.fn().qual, Facts: facts,
	})
}

func named(n *node) []*node {
	if n == nil {
		return nil
	}
	return n.NamedKids()
}

func children(n *node) []*node {
	if n == nil {
		return nil
	}
	return n.Kids()
}

// ---------------------------------------------------------------- imports

// moduleName strips the quotes from a module specifier and keeps a relative
// path as written, so a local module never looks like a package.
func (w *walker) moduleName(n *node) string {
	s := strings.Trim(w.text(n), "\"'`")
	return indexer.Truncate(s, maxFrag)
}

// collectImports records import statements and top-level `require` bindings.
func (w *walker) collectImports(n *node) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "import_statement":
		src := w.moduleName(n.ChildByFieldName("source"))
		if src == "" {
			return
		}
		w.modules[src] = true
		for _, c := range named(n) {
			if c.Kind() != "import_clause" {
				continue
			}
			for _, k := range named(c) {
				switch k.Kind() {
				case "identifier": // import ax from "axios"
					w.imports[w.text(k)] = src
				case "namespace_import": // import * as ax from "axios"
					for _, id := range named(k) {
						if id.Kind() == "identifier" {
							w.imports[w.text(id)] = src
						}
					}
				case "named_imports": // import { get as g } from "axios"
					for _, spec := range named(k) {
						if spec.Kind() != "import_specifier" {
							continue
						}
						name := w.text(spec.ChildByFieldName("name"))
						local := name
						if a := spec.ChildByFieldName("alias"); a != nil {
							local = w.text(a)
						}
						if local != "" && name != "" {
							w.imports[local] = src + "." + name
						}
					}
				}
			}
		}
	case "variable_declarator":
		// const ax = require("axios"), const { get } = require("axios")
		val := n.ChildByFieldName("value")
		if src, ok := w.requireTarget(val); ok {
			w.modules[src] = true
			nameNode := n.ChildByFieldName("name")
			switch nameNode.Kind() {
			case "identifier":
				w.imports[w.text(nameNode)] = src
			case "object_pattern":
				for _, p := range named(nameNode) {
					switch p.Kind() {
					case "shorthand_property_identifier_pattern", "shorthand_property_identifier":
						w.imports[w.text(p)] = src + "." + w.text(p)
					case "pair_pattern":
						key := w.text(p.ChildByFieldName("key"))
						local := w.text(p.ChildByFieldName("value"))
						if key != "" && local != "" {
							w.imports[local] = src + "." + key
						}
					}
				}
			}
		}
	}
	for _, c := range children(n) {
		w.collectImports(c)
	}
}

// collectDestructured binds names destructured from an imported module
// binding: `import pg from "pg"; const { Client } = pg` makes Client
// pg.Client, as `const { Client } = require("pg")` already does. It runs
// after collectImports because imports are hoisted.
func (w *walker) collectDestructured(n *node) {
	if n == nil {
		return
	}
	if n.Kind() == "variable_declarator" {
		val, nameNode := n.ChildByFieldName("value"), n.ChildByFieldName("name")
		if val != nil && nameNode != nil && nameNode.Kind() == "object_pattern" {
			if _, req := w.requireTarget(val); !req {
				if src, ok := w.importedModule(val); ok {
					w.bindPattern(nameNode, src)
				}
			}
		}
	}
	for _, c := range children(n) {
		w.collectDestructured(c)
	}
}

// importedModule resolves an identifier, or a member of one, bound by an
// import or require (not a local variable): `pg` or `pg.default`.
func (w *walker) importedModule(n *node) (string, bool) {
	switch n.Kind() {
	case "identifier":
		t, ok := w.imports[w.text(n)]
		return t, ok
	case "parenthesized_expression":
		if c := n.NamedChild(0); c != nil {
			return w.importedModule(c)
		}
	case "member_expression":
		base, ok := w.importedModule(n.ChildByFieldName("object"))
		prop := w.text(n.ChildByFieldName("property"))
		if !ok || prop == "" {
			return "", false
		}
		if prop == "default" { // the default export of a CommonJS module is the module
			return base, true
		}
		return base + "." + prop, true
	}
	return "", false
}

// bindPattern binds each name of an object pattern to src.key, without
// replacing a binding an import already made.
func (w *walker) bindPattern(pat *node, src string) {
	for _, p := range named(pat) {
		switch p.Kind() {
		case "shorthand_property_identifier_pattern", "shorthand_property_identifier":
			if _, taken := w.imports[w.text(p)]; !taken {
				w.imports[w.text(p)] = src + "." + w.text(p)
			}
		case "pair_pattern":
			key := w.text(p.ChildByFieldName("key"))
			v := p.ChildByFieldName("value")
			if v == nil || v.Kind() != "identifier" || key == "" {
				continue
			}
			if _, taken := w.imports[w.text(v)]; !taken {
				w.imports[w.text(v)] = src + "." + key
			}
		}
	}
}

// requireTarget reports the module of a require("x") call, including
// require("x").y and await import("x").
func (w *walker) requireTarget(n *node) (string, bool) {
	if n == nil {
		return "", false
	}
	switch n.Kind() {
	case "await_expression", "parenthesized_expression":
		if c := n.NamedChild(0); c != nil {
			return w.requireTarget(c)
		}
	case "member_expression":
		if t, ok := w.requireTarget(n.ChildByFieldName("object")); ok {
			// require("pg").Pool is pg.Pool; .default is the module itself
			// (CommonJS interop for a default export).
			if p := w.text(n.ChildByFieldName("property")); p != "" && p != "default" {
				return t + "." + p, true
			}
			return t, true
		}
	case "call_expression":
		fn := n.ChildByFieldName("function")
		if fn == nil {
			return "", false
		}
		if k := fn.Kind(); k == "identifier" && w.text(fn) == "require" || k == "import" {
			args := n.ChildByFieldName("arguments")
			for _, a := range named(args) {
				if a.Kind() == "string" || a.Kind() == "template_string" {
					return w.moduleName(a), true
				}
			}
		}
	}
	return "", false
}

// ---------------------------------------------------------------- name resolution

// resolve returns the dotted name an expression refers to, and whether it was
// resolved through an import or a known local assignment.
func (w *walker) resolve(n *node) (string, bool) {
	if n == nil {
		return "", false
	}
	switch n.Kind() {
	case "identifier", "shorthand_property_identifier":
		name := w.text(n)
		if t, ok := w.imports[name]; ok {
			return t, true
		}
		for i := len(w.fns) - 1; i >= 0; i-- {
			if t, ok := w.fns[i].vars[name]; ok {
				return t, true
			}
		}
		if globals[name] {
			return name, true
		}
		return name, false
	case "this":
		if len(w.classes) > 0 {
			return w.classes[len(w.classes)-1], true
		}
		return "this", false
	case "member_expression":
		obj, ok := w.resolve(n.ChildByFieldName("object"))
		prop := w.text(n.ChildByFieldName("property"))
		if obj == "" {
			return prop, false
		}
		if prop == "" {
			return obj, ok
		}
		return obj + "." + prop, ok
	case "call_expression":
		// axios.create().get(...) -> axios.create.get
		if t, ok := w.resolve(n.ChildByFieldName("function")); ok {
			return t, true
		}
	case "await_expression", "parenthesized_expression", "non_null_expression", "as_expression", "satisfies_expression":
		if c := n.NamedChild(0); c != nil {
			return w.resolve(c)
		}
	case "new_expression":
		if t, ok := w.resolve(n.ChildByFieldName("constructor")); ok {
			return t, true
		}
	}
	return indexer.Truncate(collapse(w.text(n)), maxFrag), false
}

// globals are standard runtime names that need no import.
var globals = map[string]bool{"fetch": true, "setTimeout": true, "setInterval": true, "console": true,
	"process": true, "JSON": true, "Promise": true, "AbortController": true, "AbortSignal": true, "XMLHttpRequest": true}

// ---------------------------------------------------------------- walking

func (w *walker) visit(n *node) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "function_declaration", "function_expression", "generator_function_declaration", "method_definition":
		w.function(n)
		return
	case "arrow_function":
		w.function(n)
		return
	case "class_declaration", "class":
		name := w.text(n.ChildByFieldName("name"))
		w.classes = append(w.classes, name)
		for _, c := range children(n) {
			w.visit(c)
		}
		w.classes = w.classes[:len(w.classes)-1]
		return
	case "variable_declarator":
		w.declarator(n)
	case "assignment_expression":
		w.assignment(n)
	case "call_expression", "new_expression":
		w.call(n)
	case "regex":
		w.regexLiteral(n)
	case "try_statement":
		w.try(n)
		return
	case "for_statement", "for_in_statement", "while_statement", "do_statement":
		w.loop(n)
		return
	case "string", "template_string":
		w.sqlString(n)
	}
	for _, c := range children(n) {
		w.visit(c)
	}
}

// function records a function site and walks its body in a new scope.
// nameFromParent names a function expression after what it is assigned to:
// a variable, an object property (`getCurrentUser: () => ...`), a class
// field, or the key it is stored under. Arrow functions in an object of API
// helpers are the common case, and "(anonymous)" for every one of them makes
// findings in such a file indistinguishable.
func (w *walker) nameFromParent(n *node) string {
	p := n.Parent()
	for p != nil && (p.Kind() == "parenthesized_expression" || p.Kind() == "as_expression" ||
		p.Kind() == "satisfies_expression" || p.Kind() == "non_null_expression") {
		p = p.Parent()
	}
	if p == nil {
		return ""
	}
	switch p.Kind() {
	case "variable_declarator", "public_field_definition", "field_definition", "property_signature":
		return w.text(p.ChildByFieldName("name"))
	case "pair", "pair_pattern":
		return w.propertyName(p.ChildByFieldName("key"))
	case "assignment_expression":
		left := p.ChildByFieldName("left")
		if left == nil {
			return ""
		}
		if left.Kind() == "member_expression" {
			return w.text(left.ChildByFieldName("property"))
		}
		return w.text(left)
	}
	return ""
}

// propertyName reads an object key, which may be quoted or computed.
func (w *walker) propertyName(k *node) string {
	if k == nil {
		return ""
	}
	switch k.Kind() {
	case "string":
		if v, ok := w.stringValue(k); ok {
			return v
		}
		return ""
	case "computed_property_name":
		return ""
	}
	return w.text(k)
}

func (w *walker) function(n *node) {
	name := w.text(n.ChildByFieldName("name"))
	if name == "" {
		name = w.nameFromParent(n)
	}
	if name == "" {
		name = "(anonymous)"
	}
	qual := name
	if len(w.classes) > 0 && w.classes[len(w.classes)-1] != "" {
		qual = w.classes[len(w.classes)-1] + "." + name
	}
	async := false
	for _, c := range children(n) {
		if c.Kind() == "async" {
			async = true
		}
	}
	params := n.ChildByFieldName("parameters")
	nparams := 0
	for _, p := range named(params) {
		if p.Kind() != "comment" {
			nparams++
		}
	}
	body := n.ChildByFieldName("body")
	s := w.summarize(body)
	ex := w.exits(body)
	w.add(indexer.SiteFunction, n, map[string]any{
		"exits": orEmpty(ex.Exits), "finally": orEmpty(ex.Finally),
		"name": name, "qualified": qual, "async": async, "is_async": async,
		"params": int64(nparams), "in_class": len(w.classes) > 0,
		"is_route": w.routeFns[n.StartByte()], "is_test": false,
		"calls": orEmpty(s.calls), "names": orEmpty(s.names), "strings": orEmpty(s.strings),
		"call_args": orEmpty(s.callArgs),
		"raises":    s.hasThrow, "returns": s.hasReturn,
	})
	pnode := params
	if pnode == nil {
		pnode = n.ChildByFieldName("parameter") // x => ...
	}
	w.fns = append(w.fns, &fnCtx{name: name, qual: qual, async: async, route: w.routeFns[n.StartByte()],
		vars: map[string]string{}, clientOpts: map[string][]any{}, strings: orEmpty(s.strings), names: orEmpty(s.names),
		scope: w.scanScope(body, pnode)})
	for _, c := range children(n) {
		w.visit(c)
	}
	w.fns = w.fns[:len(w.fns)-1]
}

// declarator records what a local name was assigned from, for resolution.
func (w *walker) declarator(n *node) {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil || nameNode.Kind() != "identifier" {
		return
	}
	val := n.ChildByFieldName("value")
	if val == nil {
		return
	}
	if t, ok := w.resolve(val); ok && t != "" {
		w.fn().vars[w.text(nameNode)] = t
	}
	if opts, ok := w.clientConfig(val); ok {
		w.fn().clientOpts[w.text(nameNode)] = opts
	}
}

func (w *walker) assignment(n *node) {
	left := n.ChildByFieldName("left")
	right := n.ChildByFieldName("right")
	if left == nil || left.Kind() != "identifier" || right == nil {
		return
	}
	if t, ok := w.resolve(right); ok && t != "" {
		w.fn().vars[w.text(left)] = t
	}
	if opts, ok := w.clientConfig(right); ok {
		w.fn().clientOpts[w.text(left)] = opts
	}
}

// clientFactory matches the calls that build a pre-configured client, such as
// axios.create({timeout}) or got.extend({timeout}). Settings passed there
// apply to every request the instance makes.
var clientFactory = regexp.MustCompile(`\.(create|extend|defaults|withOptions)$`)

// clientConfig returns the option names of the client-factory call an
// expression comes from. A call made through that instance is already
// configured by them, even though its own argument list is empty.
func (w *walker) clientConfig(val *node) ([]any, bool) {
	v := val
	for v != nil {
		switch v.Kind() {
		case "await_expression", "parenthesized_expression", "non_null_expression", "as_expression", "satisfies_expression":
			v = v.NamedChild(0)
			continue
		}
		break
	}
	if v == nil || v.Kind() != "call_expression" {
		return nil, false
	}
	callee, _ := w.resolve(v.ChildByFieldName("function"))
	if !clientFactory.MatchString(callee) {
		return nil, false
	}
	return w.args(v.ChildByFieldName("arguments")).kwargs, true
}

// clientOptsFor finds the options recorded for a local name, innermost
// function first, the way resolve looks up a name.
func (w *walker) clientOptsFor(name string) ([]any, bool) {
	for i := len(w.fns) - 1; i >= 0; i-- {
		if o, ok := w.fns[i].clientOpts[name]; ok {
			return o, true
		}
	}
	return nil, false
}

// ---------------------------------------------------------------- calls

type argFacts struct {
	nargs               int64
	kwargs              []any
	kwarg               map[string]any
	kwSplat, argSplat   bool
	firstString         string
	firstStringIsString bool
	anyString           string
	anyStringFound      bool
	args                []any          // positional argument texts
	argValues           map[string]any // position -> literal value
	kwargValues         map[string]any // option -> literal value
	argVars, kwargVars  map[string]any // position or option -> variable whose literal value was used
}

// args reads a call's arguments. The keys of the options object — the last
// object literal argument — stand in for Python's keyword arguments, because
// that is how JavaScript APIs take named settings.
func (w *walker) args(al *node) argFacts {
	a := argFacts{kwargs: []any{}, kwarg: map[string]any{}, args: []any{}, argValues: map[string]any{}, kwargValues: map[string]any{},
		argVars: map[string]any{}, kwargVars: map[string]any{}}
	if al == nil {
		return a
	}
	var objects []*node
	for _, c := range named(al) {
		if c.Kind() == "comment" {
			continue
		}
		if lit, ok := w.literal(c); ok {
			a.argValues[strconv.FormatInt(a.nargs, 10)] = lit
		} else if lit, ok := w.constValue(c); ok {
			a.argValues[strconv.FormatInt(a.nargs, 10)] = lit
			a.argVars[strconv.FormatInt(a.nargs, 10)] = w.text(c)
		}
		a.args = append(a.args, w.frag(c))
		a.nargs++
		switch c.Kind() {
		case "spread_element":
			a.argSplat = true
		case "object":
			objects = append(objects, c)
		case "string", "template_string":
			s, ok := w.stringValue(c)
			if ok && !a.anyStringFound {
				a.anyString, a.anyStringFound = s, true
			}
			if a.nargs == 1 {
				a.firstString, a.firstStringIsString = s, ok
			}
		}
		if a.nargs == 1 && a.firstString == "" && !a.firstStringIsString {
			if s, ok := w.stringValue(c); ok {
				a.firstString, a.firstStringIsString = s, true
			}
		}
	}
	if len(objects) == 0 {
		return a
	}
	opts := objects[len(objects)-1]
	for _, p := range named(opts) {
		switch p.Kind() {
		case "pair":
			key := strings.Trim(w.text(p.ChildByFieldName("key")), "\"'`")
			if key == "" {
				continue
			}
			if len(a.kwargs) < maxList {
				a.kwargs = append(a.kwargs, key)
				a.kwarg[key] = w.frag(p.ChildByFieldName("value"))
				if lit, ok := w.literal(p.ChildByFieldName("value")); ok {
					a.kwargValues[key] = lit
				} else if lit, ok := w.constValue(p.ChildByFieldName("value")); ok {
					a.kwargValues[key] = lit
					a.kwargVars[key] = w.text(p.ChildByFieldName("value"))
				}
			}
		case "shorthand_property_identifier":
			key := w.text(p)
			if len(a.kwargs) < maxList {
				a.kwargs = append(a.kwargs, key)
				a.kwarg[key] = key
			}
		case "spread_element":
			a.kwSplat = true
		}
	}
	return a
}

// stringValue returns the text of a string or a template string with no
// substitutions, so a check sees a literal or nothing.
// literal returns the value of a literal expression: a number, a string or
// a template without substitutions, or a boolean.
func (w *walker) literal(n *node) (any, bool) {
	if n == nil {
		return nil, false
	}
	switch n.Kind() {
	case "number":
		return indexer.ParseNumber(w.text(n))
	case "true":
		return true, true
	case "false":
		return false, true
	case "unary_expression":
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
	case "string":
		return w.stringValue(n)
	case "template_string":
		for _, c := range children(n) {
			if c.Kind() == "template_substitution" {
				return nil, false
			}
		}
		return w.stringValue(n)
	}
	return nil, false
}

// sharedState finds module-level mutable state — in a server process it is
// shared by every request — and records writes to it from functions.
func (w *walker) sharedState(root *node) []any {
	state := []any{}
	mod := map[string]string{}
	for _, st := range named(root) {
		d := st
		if d.Kind() == "export_statement" {
			if x := d.ChildByFieldName("declaration"); x != nil {
				d = x
			}
		}
		if d.Kind() != "lexical_declaration" && d.Kind() != "variable_declaration" {
			continue
		}
		isConst := strings.HasPrefix(w.text(d), "const")
		for _, v := range named(d) {
			if v.Kind() != "variable_declarator" {
				continue
			}
			nm, val := v.ChildByFieldName("name"), v.ChildByFieldName("value")
			if nm == nil || nm.Kind() != "identifier" || val == nil {
				continue
			}
			kind := indexer.MutableKind(w.text(val))
			if kind == "" && val.Kind() == "object" {
				kind = "map"
			}
			if kind == "" && !isConst && val.Kind() == "number" {
				kind = "counter"
			}
			if kind == "" {
				continue
			}
			mod[w.text(nm)] = kind
			state = append(state, map[string]any{"name": w.text(nm), "kind": kind, "scope": "module", "line": int64(int(nm.Row()) + 1)})
		}
	}
	if len(mod) == 0 {
		return state
	}
	add := func(at *node, name, op string) {
		w.sites = append(w.sites, indexer.Site{Kind: indexer.SiteSharedWrite, Line: int(at.Row()) + 1, EndLine: int(at.EndRow()) + 1,
			Col: int(at.Col()) + 1, Facts: map[string]any{"var": name, "scope": "module", "op": op, "under_lock": false}})
	}
	var inFn func(n *node, locals map[string]bool)
	inFn = func(n *node, locals map[string]bool) {
		if jsFunctionKinds[n.Kind()] {
			inner := map[string]bool{}
			for k := range locals {
				inner[k] = true
			}
			// Names this function declares or takes shadow the module's.
			for name := range w.declared(n.ChildByFieldName("body"), firstNonNil(n.ChildByFieldName("parameters"), n.ChildByFieldName("parameter"))) {
				if _, ok := mod[name]; ok {
					inner[name] = true
				}
			}
			for _, c := range named(n) {
				inFn(c, inner)
			}
			return
		}
		if locals != nil {
			shared := func(x *node) (string, bool) {
				if x == nil || x.Kind() != "identifier" {
					return "", false
				}
				_, ok := mod[w.text(x)]
				return w.text(x), ok && !locals[w.text(x)]
			}
			switch n.Kind() {
			case "assignment_expression", "augmented_assignment_expression":
				l := n.ChildByFieldName("left")
				op := "assign"
				if n.Kind() == "augmented_assignment_expression" {
					op = "augmented"
				}
				if l != nil && (l.Kind() == "subscript_expression" || l.Kind() == "member_expression") {
					if name, ok := shared(l.ChildByFieldName("object")); ok {
						add(n, name, "subscript")
					}
				} else if name, ok := shared(l); ok {
					add(n, name, op)
				}
			case "update_expression":
				arg := n.ChildByFieldName("argument")
				if arg == nil {
					arg = n.NamedChild(0)
				}
				if name, ok := shared(arg); ok {
					add(n, name, "augmented")
				}
			case "unary_expression":
				if strings.HasPrefix(w.text(n), "delete ") {
					if a := n.ChildByFieldName("argument"); a != nil && (a.Kind() == "subscript_expression" || a.Kind() == "member_expression") {
						if name, ok := shared(a.ChildByFieldName("object")); ok {
							add(n, name, "delete")
						}
					}
				}
			case "call_expression":
				if f := n.ChildByFieldName("function"); f != nil && f.Kind() == "member_expression" {
					if indexer.MutatingMethod.MatchString(w.text(f.ChildByFieldName("property"))) {
						if name, ok := shared(f.ChildByFieldName("object")); ok {
							add(n, name, "method")
						}
					}
				}
			}
		}
		for _, c := range named(n) {
			inFn(c, locals)
		}
	}
	inFn(root, nil)
	return state
}

// declared returns the names a function declares (parameters, let/const/var,
// function and class declarations, catch parameters), not the names it
// only assigns.
func (w *walker) declared(body, params *node) map[string]bool {
	out := map[string]bool{}
	var ids func(t *node)
	ids = func(t *node) {
		if t == nil {
			return
		}
		switch t.Kind() {
		case "identifier", "shorthand_property_identifier_pattern":
			out[w.text(t)] = true
			return
		case "type_annotation":
			return
		case "pair_pattern":
			ids(t.ChildByFieldName("value"))
			return
		case "assignment_pattern":
			ids(t.ChildByFieldName("left"))
			return
		}
		for _, c := range named(t) {
			ids(c)
		}
	}
	ids(params)
	var walk func(n *node)
	walk = func(n *node) {
		if n == nil {
			return
		}
		if jsFunctionKinds[n.Kind()] || n.Kind() == "class_declaration" {
			if nm := n.ChildByFieldName("name"); nm != nil && (n.Kind() == "function_declaration" || n.Kind() == "class_declaration" || n.Kind() == "generator_function_declaration") {
				out[w.text(nm)] = true
			}
			return
		}
		switch n.Kind() {
		case "variable_declarator":
			ids(n.ChildByFieldName("name"))
		case "catch_clause":
			ids(n.ChildByFieldName("parameter"))
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return out
}

func firstNonNil(a, b *node) *node {
	if a != nil {
		return a
	}
	return b
}

// assignedTo returns the variable a call's result is stored in:
// `const conn = await pool.connect()` gives conn.
func (w *walker) assignedTo(call *node) string {
	cur := call
	p := cur.Parent()
	if p != nil && p.Kind() == "await_expression" {
		cur, p = p, p.Parent()
	}
	if p == nil {
		return ""
	}
	switch p.Kind() {
	case "variable_declarator":
		if nm := p.ChildByFieldName("name"); nm != nil && nm.Kind() == "identifier" && p.ChildByFieldName("value") != nil && p.ChildByFieldName("value").StartByte() == cur.StartByte() {
			return w.text(nm)
		}
	case "assignment_expression":
		if r := p.ChildByFieldName("right"); r != nil && r.StartByte() == cur.StartByte() {
			if l := p.ChildByFieldName("left"); l != nil && (l.Kind() == "identifier" || l.Kind() == "member_expression") {
				return w.text(l)
			}
		}
	}
	return ""
}

// exits lists a function body's returns and throws, and its finally
// blocks, without entering nested functions.
func (w *walker) exits(body *node) indexer.ExitFacts {
	var e indexer.ExitFacts
	if body == nil {
		return e
	}
	var walk func(n *node)
	walk = func(n *node) {
		if jsFunctionKinds[n.Kind()] || n.Kind() == "class_declaration" {
			return
		}
		switch n.Kind() {
		case "return_statement":
			e.Exit(int(n.Row())+1, "return")
		case "throw_statement":
			e.Exit(int(n.Row())+1, "throw")
		case "finally_clause":
			e.FinallyBlock(int(n.Row())+1, int(n.EndRow())+1)
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return e
}

// constValue resolves a variable to the literal it was assigned, when it is
// assigned exactly once in the innermost function that binds it.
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

var jsFunctionKinds = map[string]bool{"function_declaration": true, "function_expression": true, "function": true,
	"arrow_function": true, "method_definition": true, "generator_function_declaration": true, "generator_function": true}

// scanScope records the names a function (or module) binds, and the literal
// value of those bound once. Block scopes are folded into the function, which
// only makes the tracking more conservative.
func (w *walker) scanScope(body, params *node) *indexer.Scope {
	s := indexer.NewScope()
	var bindAll func(t *node)
	bindAll = func(t *node) {
		if t == nil {
			return
		}
		switch t.Kind() {
		case "identifier", "shorthand_property_identifier_pattern":
			s.Bind(w.text(t))
			return
		case "pair_pattern":
			bindAll(t.ChildByFieldName("value"))
			return
		case "assignment_pattern":
			bindAll(t.ChildByFieldName("left"))
			return
		}
		for _, c := range named(t) {
			if c.Kind() == "type_annotation" {
				continue
			}
			bindAll(c)
		}
	}
	if params != nil {
		bindAll(params)
	}
	if body == nil {
		return s
	}
	var walk func(n *node)
	walk = func(n *node) {
		if jsFunctionKinds[n.Kind()] {
			if nm := n.ChildByFieldName("name"); nm != nil && n.Kind() != "method_definition" && n.Kind() != "function_expression" {
				s.Bind(w.text(nm))
			}
			return
		}
		switch n.Kind() {
		case "class_declaration":
			if nm := n.ChildByFieldName("name"); nm != nil {
				s.Bind(w.text(nm))
			}
			return
		case "variable_declarator":
			nm, v := n.ChildByFieldName("name"), n.ChildByFieldName("value")
			// Only const: a let or var can be reassigned from a closure,
			// which this function's scan does not enter.
			isConst := n.Parent() != nil && n.Parent().Kind() == "lexical_declaration" && strings.HasPrefix(w.text(n.Parent()), "const")
			if nm != nil && nm.Kind() == "identifier" {
				if lit, ok := w.literal(v); ok && isConst {
					s.BindLiteral(w.text(nm), lit)
				} else {
					s.Bind(w.text(nm))
				}
			} else {
				bindAll(nm)
			}
		case "assignment_expression", "augmented_assignment_expression":
			if l := n.ChildByFieldName("left"); l != nil && (l.Kind() == "identifier" || strings.HasSuffix(l.Kind(), "_pattern")) {
				bindAll(l)
			}
		case "update_expression":
			if a := n.ChildByFieldName("argument"); a != nil && a.Kind() == "identifier" {
				s.Bind(w.text(a))
			}
		case "for_in_statement":
			bindAll(n.ChildByFieldName("left"))
		case "catch_clause":
			bindAll(n.ChildByFieldName("parameter"))
		case "import_clause", "import_specifier", "namespace_import":
			bindAll(n)
			return
		}
		for _, c := range named(n) {
			walk(c)
		}
	}
	walk(body)
	return s
}

// regexLiteral records a /pattern/flags literal.
func (w *walker) regexLiteral(n *node) {
	fc := w.fn()
	w.add(indexer.SiteRegex, n, indexer.RegexFacts(w.text(n.ChildByFieldName("pattern")), indexer.RegexBacktracking, "literal", map[string]any{
		"flags": w.text(n.ChildByFieldName("flags")), "function": fc.name, "in_async": fc.async,
		"in_function": len(w.fns) > 1, "in_route": fc.route, "loop_depth": int64(w.loopDepth),
	}))
}

func (w *walker) stringValue(n *node) (string, bool) {
	if n == nil {
		return "", false
	}
	switch n.Kind() {
	case "string":
		var b strings.Builder
		for _, c := range named(n) {
			if c.Kind() == "string_fragment" || c.Kind() == "escape_sequence" {
				b.WriteString(w.text(c))
			}
		}
		return indexer.Truncate(b.String(), maxString), true
	case "template_string":
		var b strings.Builder
		for _, c := range children(n) {
			switch c.Kind() {
			case "string_fragment":
				b.WriteString(w.text(c))
			case "template_substitution":
				b.WriteString("?")
			}
		}
		return indexer.Truncate(b.String(), maxString), true
	}
	return "", false
}

func (w *walker) callInfo(n *node) map[string]any {
	fnode := n.ChildByFieldName("function")
	if n.Kind() == "new_expression" {
		fnode = n.ChildByFieldName("constructor")
	}
	callee, ok := w.resolve(fnode)
	name, receiver, rtype := callee, "", ""
	if fnode != nil && fnode.Kind() == "member_expression" {
		name = w.text(fnode.ChildByFieldName("property"))
		obj := fnode.ChildByFieldName("object")
		receiver = w.frag(obj)
		if t, rok := w.resolve(obj); rok {
			rtype = t
		}
	} else if fnode != nil {
		name = w.text(fnode)
	}
	return map[string]any{"callee": callee, "resolved": ok, "name": name, "receiver": receiver, "receiver_type": rtype}
}

// receiverScope says where the object a call goes through was built:
// "module" for a name bound once at the top of the file
// (`const memory = new BufferMemory()`), "function" for one bound once in an
// enclosing function, and "" when that is not known (a parameter, an import,
// a name assigned more than once, `this`). The innermost scope that binds the
// name decides, so a parameter hides a module-level name of the same spelling.
func (w *walker) receiverScope(obj *node) string {
	for obj != nil && (obj.Kind() == "member_expression" || obj.Kind() == "non_null_expression" || obj.Kind() == "parenthesized_expression") {
		if obj.Kind() == "member_expression" {
			obj = obj.ChildByFieldName("object")
		} else {
			obj = obj.NamedChild(0)
		}
	}
	if obj == nil || obj.Kind() != "identifier" {
		return ""
	}
	name := w.text(obj)
	for i := len(w.fns) - 1; i >= 0; i-- {
		sc := w.fns[i].scope
		if !sc.Has(name) {
			continue
		}
		if _, built := w.fns[i].vars[name]; !built || sc.Count(name) > 1 {
			return ""
		}
		if i == 0 {
			return "module"
		}
		return "function"
	}
	return ""
}

func (w *walker) call(n *node) {
	f := w.callInfo(n)
	a := w.args(n.ChildByFieldName("arguments"))
	parent := n.Parent()
	awaited := false
	for p := parent; p != nil; p = p.Parent() {
		if p.Kind() == "await_expression" {
			awaited = true
		}
		break
	}
	stmt := parent
	if awaited && parent != nil {
		stmt = parent.Parent()
	}
	discarded := stmt != nil && stmt.Kind() == "expression_statement"
	fc := w.fn()
	f["kwargs"], f["kwarg"], f["nargs"] = a.kwargs, a.kwarg, a.nargs
	// Options the receiver was created with (axios.create({timeout})), so a
	// check can see that an instance call is already configured.
	f["client_kwargs"] = []any{}
	if fnode := n.ChildByFieldName("function"); fnode != nil && fnode.Kind() == "member_expression" {
		if obj := fnode.ChildByFieldName("object"); obj != nil && obj.Kind() == "identifier" {
			if opts, ok := w.clientOptsFor(w.text(obj)); ok {
				f["client_kwargs"] = opts
			}
		}
	}
	// Where the receiver was built: a "module" object is one instance shared
	// by every request the process serves.
	f["receiver_scope"] = ""
	if fnode := n.ChildByFieldName("function"); fnode != nil && fnode.Kind() == "member_expression" {
		f["receiver_scope"] = w.receiverScope(fnode.ChildByFieldName("object"))
	}
	f["args"], f["arg_values"], f["kwarg_values"] = a.args, a.argValues, a.kwargValues
	f["arg_vars"], f["kwarg_vars"] = a.argVars, a.kwargVars
	f["has_kwargs_splat"], f["has_args_splat"] = a.kwSplat, a.argSplat
	f["first_string"] = a.firstString
	f["sql_verb"] = ""
	if a.firstStringIsString {
		f["sql_verb"] = sqlVerb(a.firstString)
	}
	f["awaited"], f["discarded"] = awaited, discarded
	f["is_new"] = n.Kind() == "new_expression"
	f["chain"] = w.chain(n)
	f["is_decorator"] = false
	f["context_manager"] = false
	f["in_async"] = fc.async
	f["loop_depth"] = int64(w.loopDepth)
	f["in_comprehension"] = false
	f["in_try"] = w.tryDepth > 0
	f["in_except"] = w.catchDpth > 0
	f["in_catch"] = w.catchDpth > 0
	f["in_function"] = len(w.fns) > 1
	f["in_route"] = fc.route
	f["function"] = fc.name
	f["handled"] = w.promiseHandled(n)
	f["arg_calls"] = w.argCalls(n)
	f["assigned_to"] = w.assignedTo(n)
	w.add(indexer.SiteCall, n, f)
	if callee, _ := f["callee"].(string); (callee == "RegExp" || callee == "globalThis.RegExp") && a.firstStringIsString {
		w.add(indexer.SiteRegex, n, indexer.RegexFacts(a.firstString, indexer.RegexBacktracking, "RegExp", map[string]any{
			"flags": func() string { s, _ := a.argValues["1"].(string); return s }(), "function": fc.name, "in_async": fc.async,
			"in_function": len(w.fns) > 1, "in_route": fc.route, "loop_depth": int64(w.loopDepth),
		}))
	}
	if lvl := logLevel(f); lvl != "" && a.anyStringFound {
		w.add(indexer.SiteLog, n, map[string]any{
			"level": lvl, "template": a.anyString, "logger": f["receiver"], "function": fc.name,
			"in_except": w.catchDpth > 0, "in_catch": w.catchDpth > 0,
		})
	}
	// Children are walked by visit, which falls through after calling this.
}

// promiseHandled reports whether a call is part of a chain that handles
// rejection with .catch(...) or is awaited inside a try.
func (w *walker) promiseHandled(n *node) bool {
	if w.tryDepth > 0 {
		return true
	}
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case "member_expression":
			if w.text(p.ChildByFieldName("property")) == "catch" {
				return true
			}
		case "call_expression", "await_expression", "parenthesized_expression":
		default:
			return false
		}
	}
	return false
}

// chain names the method calls applied to a call's result, e.g.
// fetch(...).then(...).catch(...) -> ["then", "catch"].
func (w *walker) chain(n *node) []any {
	out := []any{}
	cur := n
	for p := cur.Parent(); p != nil; p = p.Parent() {
		if p.Kind() != "member_expression" {
			if p.Kind() == "await_expression" || p.Kind() == "parenthesized_expression" {
				continue
			}
			break
		}
		prop := w.text(p.ChildByFieldName("property"))
		if prop != "" && len(out) < maxList {
			out = append(out, prop)
		}
		p = p.Parent()
		if p == nil || p.Kind() != "call_expression" {
			break
		}
	}
	return out
}

var logLevels = map[string]string{"debug": "debug", "info": "info", "log": "info", "warn": "warning",
	"warning": "warning", "error": "error", "exception": "error", "fatal": "critical", "critical": "critical",
	"trace": "debug", "verbose": "debug", "silly": "debug"}

var loggerName = regexp.MustCompile(`(?i)(^|[._])(log|logger|logging|_log|_logger|console|winston|pino|bunyan|signale|loglevel)$`)

// logLevel reports the level of a logging call, or "" if it is not one.
func logLevel(f map[string]any) string {
	name, _ := f["name"].(string)
	lvl, ok := logLevels[strings.ToLower(name)]
	if !ok {
		return ""
	}
	callee, _ := f["callee"].(string)
	recv, _ := f["receiver"].(string)
	base := callee
	if i := strings.LastIndex(callee, "."); i >= 0 {
		base = callee[:i]
	}
	if loggerName.MatchString(base) || loggerName.MatchString(recv) {
		return lvl
	}
	return ""
}

// ---------------------------------------------------------------- SQL

var sqlStart = regexp.MustCompile(`(?is)^\s*(with|select|insert|update|delete|merge|create|alter|drop|truncate)\b`)
var sqlShape = regexp.MustCompile(`(?is)\b(from|into|set|values|where|join|table)\b`)

// sqlVerb names the statement a string reads as, upper-case, as the Python
// indexer reports it, so one condition can judge either language.
func sqlVerb(s string) string {
	m := sqlStart.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	verb := strings.ToUpper(m[1])
	if verb == "WITH" {
		return "SELECT"
	}
	if !sqlShape.MatchString(s) && verb != "TRUNCATE" {
		return ""
	}
	return verb
}

func (w *walker) sqlString(n *node) {
	s, ok := w.stringValue(n)
	if !ok {
		return
	}
	verb := sqlVerb(s)
	if verb == "" {
		return
	}
	low := strings.ToLower(s)
	w.add(indexer.SiteSQL, n, map[string]any{
		"verb": verb, "text": indexer.Truncate(collapse(s), maxString),
		"interpolated": strings.Contains(w.text(n), "${"),
		"select_star":  strings.Contains(low, "select *"),
		"has_where":    strings.Contains(low, " where "),
		"has_limit":    strings.Contains(low, " limit "),
		"loop_depth":   int64(w.loopDepth),
		"function":     w.fn().name,
	})
}

// ---------------------------------------------------------------- blocks

type summary struct {
	calls       []any
	callArgs    []any // {callee, kwarg_values} for calls passing literal option values
	strings     []any
	names       []any
	comments    []any
	hasThrow    bool
	hasReturn   bool
	returnKinds []any
	hasContinue bool
	hasBreak    bool
	hasAwait    bool
}

// summarize describes a block without recording source text: which calls it
// makes, what it returns, and whether it throws, continues or breaks.
// leavesLoop reports whether n contains a return, or a break of the loop
// being summarised (not one of a nested loop or switch), outside nested
// functions.
func leavesLoop(n *node, nested bool) bool {
	if n == nil {
		return false
	}
	switch n.Kind() {
	case "return_statement":
		return true
	case "break_statement":
		return !nested || n.ChildByFieldName("label") != nil
	case "function_declaration", "function_expression", "arrow_function", "method_definition", "class_declaration":
		return false
	case "for_statement", "for_in_statement", "while_statement", "do_statement", "switch_statement":
		for _, c := range children(n) {
			if leavesLoop(c, true) {
				return true
			}
		}
		return false
	}
	for _, c := range children(n) {
		if leavesLoop(c, nested) {
			return true
		}
	}
	return false
}

func (w *walker) summarize(n *node) summary {
	var s summary
	if n == nil {
		return s
	}
	var rec func(x *node, depth int)
	rec = func(x *node, depth int) {
		if x == nil {
			return
		}
		switch x.Kind() {
		case "function_declaration", "function_expression", "arrow_function", "method_definition", "class_declaration":
			if depth > 0 {
				return // a nested function's body is its own
			}
		case "call_expression", "new_expression":
			info := w.callInfo(x)
			if len(s.calls) < maxList {
				s.calls = append(s.calls, info["callee"])
			}
			if a := w.args(x.ChildByFieldName("arguments")); len(a.kwargValues) > 0 && len(s.callArgs) < maxList {
				s.callArgs = append(s.callArgs, map[string]any{"callee": info["callee"], "kwarg_values": a.kwargValues})
			}
		case "throw_statement":
			s.hasThrow = true
		case "return_statement":
			s.hasReturn = true
			if len(s.returnKinds) < maxList {
				s.returnKinds = append(s.returnKinds, w.returnKind(x))
			}
		case "continue_statement":
			s.hasContinue = true
		case "break_statement":
			s.hasBreak = true
		case "await_expression":
			s.hasAwait = true
		case "identifier", "shorthand_property_identifier":
			if len(s.names) < maxList {
				s.names = append(s.names, w.text(x))
			}
		case "comment":
			if len(s.comments) < maxList {
				s.comments = append(s.comments, strings.ToLower(indexer.Truncate(w.text(x), maxFrag)))
			}
		case "string", "template_string":
			if v, ok := w.stringValue(x); ok && len(s.strings) < maxList {
				s.strings = append(s.strings, strings.ToLower(v))
			}
		}
		for _, c := range children(x) {
			rec(c, depth+1)
		}
	}
	rec(n, 0)
	return s
}

// returnKind names what a return statement yields, using the same vocabulary
// as the Python indexer so one condition can judge both.
func (w *walker) returnKind(r *node) string {
	v := r.NamedChild(0)
	if v == nil {
		return "bare"
	}
	switch v.Kind() {
	case "null":
		return "none"
	case "undefined":
		return "none"
	case "identifier":
		if w.text(v) == "undefined" {
			return "none"
		}
		return "name"
	case "false":
		return "false"
	case "true":
		return "true"
	case "number", "unary_expression":
		return "number"
	case "string", "template_string":
		if s, _ := w.stringValue(v); s == "" {
			return "empty_string"
		}
		return "string"
	case "array":
		if countReal(v) == 0 {
			return "empty_list"
		}
		return "list"
	case "object":
		if countReal(v) == 0 {
			return "empty_dictionary"
		}
		return "dictionary"
	case "call_expression", "new_expression", "await_expression":
		return "call"
	case "member_expression", "subscript_expression":
		return "attribute"
	}
	return v.Kind()
}

func countReal(n *node) int {
	c := 0
	for _, k := range named(n) {
		if k.Kind() != "comment" {
			c++
		}
	}
	return c
}

// ---------------------------------------------------------------- try / catch

// handlerFacts describes a catch clause. A JavaScript catch cannot select by
// type, so it is always broad; `bare` means it does not even bind the error.
func (w *walker) handlerFacts(c *node) map[string]any {
	param := c.ChildByFieldName("parameter")
	alias := ""
	if param != nil {
		alias = w.text(param)
	}
	body := c.ChildByFieldName("body")
	s := w.summarize(body)
	nstmts := 0
	onlyPass := true
	for _, st := range named(body) {
		switch st.Kind() {
		case "comment", "empty_statement":
			continue
		}
		nstmts++
		switch st.Kind() {
		case "continue_statement", "break_statement":
		default:
			onlyPass = false
		}
	}
	if nstmts == 0 {
		onlyPass = true // catch {} swallows just as silently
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
		"types": []any{}, "bare": param == nil, "broad": true, "alias": alias, "uses_alias": usesAlias,
		"only_pass": onlyPass, "empty": nstmts == 0, "statements": int64(nstmts),
		"raises": s.hasThrow, "returns": s.hasReturn, "return_kinds": orEmpty(s.returnKinds),
		"continues": s.hasContinue, "breaks": s.hasBreak,
		"calls": orEmpty(s.calls), "comments": orEmpty(s.comments), "names": orEmpty(s.names),
	}
}

func (w *walker) try(n *node) {
	body := n.ChildByFieldName("body")
	var handler, finalizer *node
	for _, c := range named(n) {
		switch c.Kind() {
		case "catch_clause":
			handler = c
		case "finally_clause":
			finalizer = c
		}
	}
	tryCalls := orEmpty(w.summarize(body).calls)

	w.tryDepth++
	w.visit(body)
	w.tryDepth--

	if handler != nil {
		f := w.handlerFacts(handler)
		f["try_calls"] = tryCalls
		f["try_effects"] = []any{} // filled by the call graph
		if body != nil {
			f["try_line"], f["try_end_line"] = int64(line(body)), int64(body.EndRow())+1
		}
		f["has_finally"] = finalizer != nil
		f["loop_depth"] = int64(w.loopDepth)
		f["in_async"] = w.fn().async
		f["in_function"] = len(w.fns) > 1
		f["in_route"] = w.fn().route
		f["function"] = w.fn().name
		w.add(indexer.SiteExcept, handler, f)
		w.catchDpth++
		w.visit(handler.ChildByFieldName("body"))
		w.catchDpth--
	}
	if finalizer != nil {
		w.visit(finalizer)
	}
}

// ---------------------------------------------------------------- loops

func (w *walker) loop(n *node) {
	infinite, counted, iterates, iterCall := false, false, false, ""
	switch n.Kind() {
	case "while_statement", "do_statement":
		cond := collapse(w.text(n.ChildByFieldName("condition")))
		infinite = cond == "(true)" || cond == "true" || cond == "(1)"
	case "for_statement":
		// The grammar gives an empty condition as a bare ";" node, as in
		// for (let i = 0; ; i++).
		if c := n.ChildByFieldName("condition"); c == nil || c.Kind() == "empty_statement" || strings.TrimSpace(w.text(c)) == ";" {
			infinite = true // for (;;)
		} else {
			counted = true // for (let i = 0; i < n; i++): an attempt counter
		}
	case "for_in_statement":
		iterates = true // for...of / for...in: one pass per item, not a retry
		if r := n.ChildByFieldName("right"); r != nil {
			if t, ok := w.resolve(r); ok {
				iterCall = t
			}
		}
	}

	body := n.ChildByFieldName("body")
	s := w.summarize(body)
	var tryCalls, handlers []any
	// try_exits says the loop has a try statement; try_returns says its
	// body leaves the loop (return or break) when the call succeeds, which
	// is what makes a loop a retry rather than a poller or a worker.
	tryExits, tryReturns := false, false
	var findTry func(x *node, depth int)
	findTry = func(x *node, depth int) {
		if x == nil {
			return
		}
		if x.Kind() == "try_statement" {
			tryExits = true
			if leavesLoop(x.ChildByFieldName("body"), false) {
				tryReturns = true
			}
			tryCalls = append(tryCalls, w.summarize(x.ChildByFieldName("body")).calls...)
			for _, c := range named(x) {
				if c.Kind() == "catch_clause" {
					handlers = append(handlers, w.handlerFacts(c))
				}
			}
			return
		}
		switch x.Kind() {
		case "function_declaration", "function_expression", "arrow_function", "method_definition":
			if depth > 0 {
				return
			}
		}
		for _, c := range children(x) {
			findTry(c, depth+1)
		}
	}
	findTry(body, 0)

	w.add(indexer.SiteLoop, n, map[string]any{
		"kind": n.Kind(), "infinite": infinite, "counted": counted, "iterates": iterates, "iter_call": iterCall,
		"depth": int64(w.loopDepth), "in_async": w.fn().async, "in_function": len(w.fns) > 1,
		"try_exits": tryExits, "try_returns": tryReturns, "awaits": s.hasAwait,
		"calls": orEmpty(s.calls), "try_calls": orEmpty(tryCalls), "handlers": orEmpty(handlers),
		"strings": orEmpty(s.strings), "names": orEmpty(s.names),
		"fn_strings": orEmpty(w.fn().strings), "fn_names": orEmpty(w.fn().names),
		"in_route": w.fn().route, "function": w.fn().name,
	})

	w.loopDepth++
	for _, c := range children(n) {
		w.visit(c)
	}
	w.loopDepth--
}

// ---------------------------------------------------------------- helpers

func orEmpty(l []any) []any {
	if l == nil {
		return []any{}
	}
	if len(l) > maxList {
		return l[:maxList]
	}
	return l
}

func sortedKeys(m map[string]bool) []any {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]any, 0, len(keys))
	for i, k := range keys {
		if i >= maxList {
			break
		}
		out = append(out, k)
	}
	return out
}

// routeMethod matches the registration of a web route: app.get("/x", handler),
// router.post(...), server.route(...). The receiver is matched by name,
// because this pass runs before local assignments are resolved.
var routeMethod = regexp.MustCompile(`(?i)^(app|router|api|server|r|express\(\))\.(get|post|put|patch|delete|del|head|options|all|use|route)$`)

// collectRoutes records every function passed to a route registration, so a
// call inside one knows it runs per request (`in_route`).
func (w *walker) collectRoutes(n *node) {
	if n == nil {
		return
	}
	if n.Kind() == "call_expression" {
		fn := n.ChildByFieldName("function")
		if fn != nil && fn.Kind() == "member_expression" && routeMethod.MatchString(collapse(w.text(fn))) {
			for _, a := range named(n.ChildByFieldName("arguments")) {
				switch a.Kind() {
				case "arrow_function", "function_expression", "function_declaration":
					w.routeFns[a.StartByte()] = true
				}
			}
		}
	}
	for _, c := range children(n) {
		w.collectRoutes(c)
	}
}

// ---------------------------------------------------------------- framework facts

// Web frameworks put meaning in file paths and directives, not only in calls:
// in Next.js app/api/orders/route.ts is an HTTP endpoint, "use client" puts a
// file in the browser bundle, and an exported GET is a handler. A check that
// cannot tell an endpoint from a component has little useful to say about
// either, so the indexer reports what the file is.
var (
	appRoutePath   = regexp.MustCompile(`(^|/)app/(.*/)?route\.[mc]?[jt]sx?$`)
	pagesAPIPath   = regexp.MustCompile(`(^|/)pages/api/`)
	middlewarePath = regexp.MustCompile(`(^|/)middleware\.[mc]?[jt]s$`)
	appPagePath    = regexp.MustCompile(`(^|/)app/(.*/)?(page|layout|template|loading|error)\.[mc]?[jt]sx?$`)
	routeFileTrim  = regexp.MustCompile(`/route\.[mc]?[jt]sx?$`)
	pageFileTrim   = regexp.MustCompile(`\.[mc]?[jt]sx?$`)
	catchAllSeg    = regexp.MustCompile(`\[\.\.\.([^\]]+)\]`)
	dynamicSeg     = regexp.MustCompile(`\[([^\]]+)\]`)
	routeGroupSeg  = regexp.MustCompile(`/\([^)]+\)`)
	httpMethods    = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true,
		"DELETE": true, "HEAD": true, "OPTIONS": true}
	tracingModule   = regexp.MustCompile(`(?i)(^|/)(@opentelemetry|opentelemetry|langfuse|langsmith|braintrust|@sentry|helicone|traceloop|@vercel/otel|dd-trace|newrelic)`)
	rateLimitModule = regexp.MustCompile(`(?i)(rate.?limit|throttle|bottleneck|@upstash/ratelimit|p-limit|p-queue)`)
	rateLimitCall   = regexp.MustCompile(`(?i)(rate.?limit|throttle|limiter)`)
	listenCall      = regexp.MustCompile(`(^|\.)(listen|createServer)$`)
	publicEnvPrefix = []string{"NEXT_PUBLIC_", "VITE_", "REACT_APP_", "PUBLIC_", "GATSBY_", "EXPO_PUBLIC_"}
	frameworkModule = []struct {
		re   *regexp.Regexp
		name string
	}{
		{regexp.MustCompile(`^next(/|$)`), "next"},
		{regexp.MustCompile(`^@nestjs(/|$)`), "nest"},
		{regexp.MustCompile(`^fastify(/|$)`), "fastify"},
		{regexp.MustCompile(`^express(/|$)`), "express"},
		{regexp.MustCompile(`^(koa|hapi|@hapi)(/|$)`), "koa"},
		{regexp.MustCompile(`^hono(/|$)`), "hono"},
		{regexp.MustCompile(`^(vue|svelte|@sveltejs)(/|$)`), "vue"},
		{regexp.MustCompile(`^react(-dom)?(/|$)`), "react"},
	}
)

// framework returns the file-level facts a framework-aware check reads.
func (w *walker) framework(root *node, p string) map[string]any {
	directive := w.directive(root)
	kind := routeKind(p, directive)

	// A route file's exported handlers run per request, exactly as an Express
	// handler does, so a call inside one reports in_route either way.
	methods, edge, maxDur := w.exports(root, kind)

	envReads, publicEnv := w.envReads(root)
	name := ""
	for _, fw := range frameworkModule {
		if name != "" {
			break
		}
		for mod := range w.modules {
			if fw.re.MatchString(mod) {
				name = fw.name
				break
			}
		}
	}
	if name == "" {
		switch kind {
		case "app_route", "pages_api", "page", "middleware":
			name = "next" // these path conventions are Next's own
		}
	}
	serverSide := kind == "app_route" || kind == "pages_api" || kind == "server_action" || kind == "middleware"
	return map[string]any{
		"framework":            name,
		"directive":            directive,
		"is_client":            directive == "use client" || (!serverSide && (kind == "component" || kind == "page")),
		"is_server":            serverSide || name == "express" || name == "fastify" || name == "nest" || name == "koa" || name == "hono",
		"route_kind":           kind,
		"route_path":           routePath(p, kind),
		"http_methods":         methods,
		"edge_runtime":         edge,
		"max_duration":         maxDur,
		"route_count":          int64(len(methods) + len(w.routeFns)),
		"env_reads":            envReads,
		"public_env":           publicEnv,
		"has_tracing":          w.anyModule(tracingModule),
		"has_rate_limit":       w.anyModule(rateLimitModule) || w.hasCall(root, rateLimitCall),
		"has_shutdown_handler": w.hasSignalHandler(root),
		"listens":              w.hasCall(root, listenCall),
	}
}

// directive reads a leading "use client" or "use server".
func (w *walker) directive(root *node) string {
	for _, st := range named(root) {
		if st.Kind() == "comment" {
			continue
		}
		if st.Kind() != "expression_statement" {
			return ""
		}
		if v, ok := w.stringValue(st.NamedChild(0)); ok {
			switch strings.TrimSpace(v) {
			case "use client", "use server":
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	return ""
}

// routeKind says what role the framework gives a file.
func routeKind(p, directive string) string {
	switch {
	case middlewarePath.MatchString(p):
		return "middleware"
	case appRoutePath.MatchString(p):
		return "app_route"
	case pagesAPIPath.MatchString(p):
		return "pages_api"
	case appPagePath.MatchString(p):
		return "page"
	case directive == "use server":
		return "server_action"
	case strings.HasSuffix(p, ".tsx"), strings.HasSuffix(p, ".jsx"):
		return "component"
	}
	return ""
}

// exports reads a route file's exported handlers and its route configuration,
// and marks the handlers so calls inside them report in_route.
func (w *walker) exports(root *node, kind string) (methods []any, edge bool, maxDur int64) {
	methods = []any{}
	routeFile := kind == "app_route" || kind == "pages_api" || kind == "server_action" || kind == "middleware"
	for _, st := range named(root) {
		if st.Kind() != "export_statement" {
			continue
		}
		for _, d := range named(st) {
			switch d.Kind() {
			case "function_declaration", "generator_function_declaration":
				if httpMethods[w.text(d.ChildByFieldName("name"))] {
					methods = append(methods, w.text(d.ChildByFieldName("name")))
				}
			case "lexical_declaration", "variable_declaration":
				for _, v := range named(d) {
					if v.Kind() != "variable_declarator" {
						continue
					}
					lhs := w.text(v.ChildByFieldName("name"))
					rhs := strings.Trim(collapse(w.text(v.ChildByFieldName("value"))), "\"'`")
					switch {
					case httpMethods[lhs]:
						methods = append(methods, lhs)
					case lhs == "runtime" && strings.Contains(rhs, "edge"):
						edge = true
					case lhs == "maxDuration":
						if n, err := strconv.ParseInt(rhs, 10, 64); err == nil {
							maxDur = n
						}
					}
				}
			}
		}
		if routeFile {
			w.markHandlers(st)
		}
	}
	return methods, edge, maxDur
}

// markHandlers records every function in an export, so a call inside an
// exported route handler reports in_route.
func (w *walker) markHandlers(n *node) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "function_declaration", "generator_function_declaration", "arrow_function", "function_expression":
		w.routeFns[n.StartByte()] = true
	}
	for _, c := range children(n) {
		w.markHandlers(c)
	}
}

// routePath turns a file path into the URL it serves, so a finding can name
// the endpoint: app/api/orders/[id]/route.ts -> /api/orders/{id}.
func routePath(p, kind string) string {
	switch kind {
	case "app_route":
		i := strings.LastIndex(p, "app/")
		if i < 0 {
			return ""
		}
		rest := routeFileTrim.ReplaceAllString(strings.TrimPrefix(p[i:], "app"), "")
		rest = catchAllSeg.ReplaceAllString(rest, "{$1...}")
		rest = dynamicSeg.ReplaceAllString(rest, "{$1}")
		rest = routeGroupSeg.ReplaceAllString(rest, "")
		if rest == "" {
			return "/"
		}
		return rest
	case "pages_api":
		i := strings.LastIndex(p, "pages/")
		if i < 0 {
			return ""
		}
		rest := pageFileTrim.ReplaceAllString(strings.TrimPrefix(p[i:], "pages"), "")
		rest = strings.TrimSuffix(rest, "/index")
		return dynamicSeg.ReplaceAllString(rest, "{$1}")
	}
	return ""
}

// envReads lists the environment variables a file reads, and which of them the
// bundler exposes to the browser by their prefix.
func (w *walker) envReads(root *node) ([]any, []any) {
	names, public := []any{}, []any{}
	seen := map[string]bool{}
	var rec func(n *node)
	rec = func(n *node) {
		if n == nil {
			return
		}
		if n.Kind() == "member_expression" {
			if name, ok := strings.CutPrefix(collapse(w.text(n)), "process.env."); ok && name != "" && !seen[name] {
				seen[name] = true
				if len(names) < maxList {
					names = append(names, name)
				}
				for _, pre := range publicEnvPrefix {
					if strings.HasPrefix(name, pre) && len(public) < maxList {
						public = append(public, name)
					}
				}
			}
		}
		for _, c := range children(n) {
			rec(c)
		}
	}
	rec(root)
	return names, public
}

func (w *walker) anyModule(re *regexp.Regexp) bool {
	for mod := range w.modules {
		if re.MatchString(mod) {
			return true
		}
	}
	return false
}

// hasCall reports whether the file calls anything matching re.
func (w *walker) hasCall(root *node, re *regexp.Regexp) bool {
	found := false
	var rec func(n *node)
	rec = func(n *node) {
		if n == nil || found {
			return
		}
		if n.Kind() == "call_expression" && re.MatchString(collapse(w.text(n.ChildByFieldName("function")))) {
			found = true
			return
		}
		for _, c := range children(n) {
			rec(c)
		}
	}
	rec(root)
	return found
}

// hasSignalHandler reports whether the file installs a SIGTERM or SIGINT
// handler, which is what lets a deploy drain instead of dropping work.
func (w *walker) hasSignalHandler(root *node) bool {
	found := false
	var rec func(n *node)
	rec = func(n *node) {
		if n == nil || found {
			return
		}
		if n.Kind() == "call_expression" {
			if fn := collapse(w.text(n.ChildByFieldName("function"))); fn == "process.on" || fn == "process.once" {
				for _, a := range named(n.ChildByFieldName("arguments")) {
					if v, ok := w.stringValue(a); ok && (v == "SIGTERM" || v == "SIGINT") {
						found = true
						return
					}
				}
			}
		}
		for _, c := range children(n) {
			rec(c)
		}
	}
	rec(root)
	return found
}

// argCalls lists the calls that appear inside a call's arguments, so a check
// can judge a composed expression as one shape: Promise.all(ids.map(id =>
// axios.get(id))) reports both "ids.map" and "axios.get".
func (w *walker) argCalls(n *node) []any {
	out := []any{}
	args := n.ChildByFieldName("arguments")
	if args == nil {
		return out
	}
	var rec func(x *node)
	rec = func(x *node) {
		if x == nil || len(out) >= maxList {
			return
		}
		if x.Kind() == "call_expression" || x.Kind() == "new_expression" {
			if callee, _ := w.callInfo(x)["callee"].(string); callee != "" {
				out = append(out, callee)
			}
		}
		for _, c := range children(x) {
			rec(c)
		}
	}
	rec(args)
	return out
}
