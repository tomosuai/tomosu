// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package python

// Fix templates for Python. Every action only inserts text:
// a keyword argument, a statement in an error handler, a statement before a
// loop, or an import. Anything the template cannot do safely for this exact
// code returns fixspec.NotApplicable, and the finding keeps its written
// guidance instead.

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/indexer"
)

var siteNodeKinds = map[string][]string{
	indexer.SiteCall:     {"call"},
	indexer.SiteExcept:   {"except_clause", "except_group_clause"},
	indexer.SiteLoop:     {"for_statement", "while_statement"},
	indexer.SiteFunction: {"function_definition"},
	indexer.SiteIfNone:   {"if_statement"},
}

type fixer struct {
	src     []byte
	root    *node
	file    *indexer.File
	site    *indexer.Site
	node    *node
	marker  string
	async   bool
	edits   []fixspec.Edit
	imports []string
	marked  map[int]bool // line-end offsets that already carry the marker
}

// FixEdits implements indexer.Fixer.
func (ix *Indexer) FixEdits(f *indexer.File, src []byte, site *indexer.Site, spec *fixspec.Spec, marker string) ([]fixspec.Edit, error) {
	tree := ix.p.Parse(src, nil)
	if tree == nil {
		return nil, fmt.Errorf("parser returned no tree")
	}
	root := copyTree(tree, src, ix.kinds)
	tree.Close()
	if root.HasError() {
		return nil, fixspec.NotApplicable{Reason: "the file does not parse cleanly"}
	}
	n := findSite(root, src, site)
	if n == nil {
		return nil, fixspec.NotApplicable{Reason: "the code no longer matches the finding"}
	}
	fx := &fixer{src: src, root: root, file: f, site: site, node: n, marker: marker, marked: map[int]bool{}}
	fx.async, _ = site.Facts["in_async"].(bool)
	if fn := enclosing(n, "function_definition"); fn != nil {
		used := map[string]bool{}
		collectIdents(fn, src, used)
		for _, name := range spec.RequiresUnused {
			if used[name] {
				return nil, fixspec.NotApplicable{Reason: fmt.Sprintf("the name %q is already used in this function", name)}
			}
		}
	}
	fx.imports = spec.Imports
	if fx.async && len(spec.AsyncImports) > 0 {
		fx.imports = spec.AsyncImports
	}
	for _, st := range spec.Steps {
		var err error
		switch st.Action {
		case fixspec.AddKwarg:
			err = fx.addKwarg(st)
		case fixspec.InsertInHandler:
			err = fx.insertInHandlers(st)
		case fixspec.InsertBefore:
			err = fx.insertBefore(st)
		default:
			err = fmt.Errorf("unknown fix action %q", st.Action)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := fx.addImports(); err != nil {
		return nil, err
	}
	sort.SliceStable(fx.edits, func(i, j int) bool { return fx.edits[i].Offset < fx.edits[j].Offset })
	return fx.edits, nil
}

// findSite returns the node a site was recorded for. Chained calls such as
// requests.get(u).json() start at the same place, so calls are told apart by
// the name being called.
func findSite(root *node, src []byte, s *indexer.Site) *node {
	kinds := siteNodeKinds[s.Kind]
	want := ""
	if s.Kind == indexer.SiteCall {
		if c, _ := s.Facts["callee"].(string); c != "" {
			want = c[strings.LastIndex(c, ".")+1:]
		}
	}
	var found *node
	var walk func(*node)
	walk = func(n *node) {
		if found != nil {
			return
		}
		if int(n.Row())+1 == s.Line && int(n.Col())+1 == s.Col {
			for _, k := range kinds {
				if n.Kind() == k && (want == "" || calledName(n, src) == want) {
					found = n
					return
				}
			}
		}
		if int(n.Row())+1 > s.Line {
			return
		}
		for _, c := range n.Kids() {
			walk(c)
		}
	}
	walk(root)
	return found
}

// calledName is the last name in a call's function expression.
func calledName(call *node, src []byte) string {
	fn := call.ChildByFieldName("function")
	if fn != nil {
		switch fn.Kind() {
		case "identifier":
			return fn.Utf8Text(src)
		case "attribute":
			if a := fn.ChildByFieldName("attribute"); a != nil {
				return a.Utf8Text(src)
			}
			return ""
		default:
			return ""
		}
	}
	return ""
}

func enclosing(n *node, kind string) *node {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Kind() == kind {
			return p
		}
	}
	return nil
}

func collectIdents(n *node, src []byte, out map[string]bool) {
	if n.Kind() == "identifier" {
		out[n.Utf8Text(src)] = true
	}
	for _, c := range n.Kids() {
		collectIdents(c, src, out)
	}
}

// --- text helpers ---

func (fx *fixer) lineStart(off int) int {
	for off > 0 && fx.src[off-1] != '\n' {
		off--
	}
	return off
}

func (fx *fixer) lineEnd(off int) int {
	for off < len(fx.src) && fx.src[off] != '\n' {
		off++
	}
	return off
}

func (fx *fixer) indentOf(off int) string {
	ls := fx.lineStart(off)
	i := ls
	for i < len(fx.src) && (fx.src[i] == ' ' || fx.src[i] == '\t') {
		i++
	}
	return string(fx.src[ls:i])
}

// startsLine reports whether only whitespace precedes n on its line.
func (fx *fixer) startsLine(n *node) bool {
	return strings.TrimSpace(string(fx.src[fx.lineStart(int(n.StartByte())):n.StartByte()])) == ""
}

func (fx *fixer) insert(off int, text string) {
	fx.edits = append(fx.edits, fixspec.Edit{Offset: off, Text: text})
}

// markLine appends the fix marker at the end of the line holding off, unless
// that would break the code (a backslash continuation, or inside a string).
func (fx *fixer) markLine(off int) {
	end := fx.lineEnd(off)
	if fx.marked[end] || fx.marker == "" {
		return
	}
	line := strings.TrimRight(string(fx.src[fx.lineStart(off):end]), " \t\r")
	if strings.HasSuffix(line, "\\") || fx.insideString(end) {
		return
	}
	fx.marked[end] = true
	fx.insert(end, fx.marker)
}

func (fx *fixer) insideString(off int) bool {
	var hit bool
	var walk func(*node)
	walk = func(n *node) {
		if hit || int(n.StartByte()) >= off || int(n.EndByte()) <= off {
			return
		}
		if n.Kind() == "string" || n.Kind() == "concatenated_string" {
			hit = true
			return
		}
		for _, c := range n.Kids() {
			walk(c)
		}
	}
	walk(fx.root)
	return hit
}

func (fx *fixer) statement(st fixspec.Step) (string, error) {
	text := st.Statement
	if fx.async {
		if st.AsyncStatement == "" && strings.Contains(st.Statement, "sleep(") {
			return "", fixspec.NotApplicable{Reason: "the template has no async form"}
		}
		if st.AsyncStatement != "" {
			text = st.AsyncStatement
		}
	}
	return fx.fill(text)
}

var idRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (fx *fixer) fill(text string) (string, error) {
	if strings.Contains(text, fixspec.PhError) || strings.Contains(text, fixspec.PhResult) {
		return "", fixspec.NotApplicable{Reason: "the template uses a placeholder Python fixes do not support"}
	}
	if strings.Contains(text, fixspec.PhLoopVar) {
		v, err := fx.loopVar()
		if err != nil {
			return "", err
		}
		text = strings.ReplaceAll(text, fixspec.PhLoopVar, v)
	}
	if strings.Contains(text, fixspec.PhLogger) {
		text = strings.ReplaceAll(text, fixspec.PhLogger, fx.logger())
	}
	text = strings.ReplaceAll(text, fixspec.PhFunction, fx.site.Symbol)
	return text, nil
}

func (fx *fixer) loopVar() (string, error) {
	loop := fx.node
	if loop.Kind() != "for_statement" {
		loop = enclosing(fx.node, "for_statement")
	}
	if loop == nil {
		return "", fixspec.NotApplicable{Reason: "the loop has no counter to base the wait on"}
	}
	left := loop.ChildByFieldName("left")
	if left == nil || left.Kind() != "identifier" || !idRe.MatchString(left.Utf8Text(fx.src)) || left.Utf8Text(fx.src) == "_" {
		return "", fixspec.NotApplicable{Reason: "the loop variable is not a simple name"}
	}
	return left.Utf8Text(fx.src), nil
}

// logger returns the module's logger variable, or logging.getLogger(__name__)
// (adding the import).
func (fx *fixer) logger() string {
	for _, st := range fx.root.NamedKids() {
		if st.Kind() != "expression_statement" || len(st.NamedKids()) == 0 || st.NamedKids()[0].Kind() != "assignment" {
			continue
		}
		a := st.NamedKids()[0]
		l, r := a.ChildByFieldName("left"), a.ChildByFieldName("right")
		if l == nil || r == nil || l.Kind() != "identifier" || r.Kind() != "call" {
			continue
		}
		if fn := r.ChildByFieldName("function"); fn != nil && strings.HasSuffix(fn.Utf8Text(fx.src), "getLogger") {
			return l.Utf8Text(fx.src)
		}
	}
	fx.imports = append(fx.imports, "import logging")
	return "logging.getLogger(__name__)"
}

// --- actions ---

func (fx *fixer) addKwarg(st fixspec.Step) error {
	var targets []*node
	var callees []string
	switch fx.site.Kind {
	case indexer.SiteCall:
		targets = []*node{fx.node}
		c, _ := fx.site.Facts["callee"].(string)
		callees = []string{c}
	case indexer.SiteLoop:
		re, err := regexp.Compile(st.Calls)
		if err != nil {
			return err
		}
		for i := range fx.file.Sites {
			s := &fx.file.Sites[i]
			if s.Kind != indexer.SiteCall || s.Line < fx.site.Line || s.Line > fx.site.EndLine {
				continue
			}
			c, _ := s.Facts["callee"].(string)
			if inTry, _ := s.Facts["in_try"].(bool); !inTry || !re.MatchString(c) {
				continue
			}
			if n := findSite(fx.root, fx.src, s); n != nil && withinTryOf(n, fx.node) {
				targets, callees = append(targets, n), append(callees, c)
			}
		}
		if len(targets) == 0 {
			return fixspec.NotApplicable{Reason: "no call in the loop to change"}
		}
	default:
		return fixspec.NotApplicable{Reason: "add-kwarg needs a call or loop site"}
	}
	for i, call := range targets {
		value := ""
		for _, v := range st.Values {
			if regexp.MustCompile(v.When).MatchString(callees[i]) {
				value = v.Value
				break
			}
		}
		if value == "" {
			return fixspec.NotApplicable{Reason: "no template value for " + callees[i]}
		}
		value, err := fx.fill(value)
		if err != nil {
			return err
		}
		args := call.ChildByFieldName("arguments")
		if args == nil || args.Kind() != "argument_list" {
			return fixspec.NotApplicable{Reason: "the call's arguments are not a plain list"}
		}
		var last *node
		for _, a := range args.NamedKids() {
			switch a.Kind() {
			case "comment":
				continue
			case "dictionary_splat":
				return fixspec.NotApplicable{Reason: "the call passes **kwargs, so the argument may already be set"}
			case "keyword_argument":
				if k := a.ChildByFieldName("name"); k != nil && k.Utf8Text(fx.src) == st.Kwarg {
					return fixspec.NotApplicable{Reason: st.Kwarg + " is already passed; changing it is not a drop-in fix"}
				}
			}
			last = a
		}
		switch {
		case last == nil:
			fx.insert(int(args.EndByte())-1, st.Kwarg+"="+value)
			fx.markLine(int(args.EndByte()) - 1)
		case last.Row() > args.Row() && fx.startsLine(last):
			// One argument per line: add ours on its own line, same style.
			end := int(last.EndByte())
			trailing := false
			for i := end; i < int(args.EndByte())-1; i++ {
				if fx.src[i] == ',' {
					trailing, end = true, i+1
					break
				}
				if fx.src[i] != ' ' && fx.src[i] != '\t' {
					break
				}
			}
			line := "\n" + fx.indentOf(int(last.StartByte())) + st.Kwarg + "=" + value
			if trailing {
				fx.insert(end, line+","+fx.marker)
			} else {
				fx.insert(end, ","+line+fx.marker)
			}
		default:
			fx.insert(int(last.EndByte()), ", "+st.Kwarg+"="+value)
			fx.markLine(int(args.EndByte()) - 1)
		}
	}
	return nil
}

// withinTryOf reports whether call sits in the body of a try statement that
// belongs to loop (not to a nested loop or function).
func withinTryOf(call, loop *node) bool {
	inTryBody := false
	for p := call.Parent(); p != nil; p = p.Parent() {
		if p == loop {
			return inTryBody
		}
		switch p.Kind() {
		case "function_definition", "lambda", "class_definition", "for_statement", "while_statement":
			return false
		case "block":
			if p.Parent() != nil && p.Parent().Kind() == "try_statement" && p.Field() == "body" {
				inTryBody = true
			}
		}
	}
	return false
}

func (fx *fixer) insertInHandlers(st fixspec.Step) error {
	var handlers []*node
	switch fx.site.Kind {
	case indexer.SiteExcept:
		handlers = []*node{fx.node}
	case indexer.SiteLoop:
		handlers = loopHandlers(fx.node)
		if len(handlers) == 0 {
			return fixspec.NotApplicable{Reason: "no error handler in the loop keeps retrying"}
		}
	default:
		return fixspec.NotApplicable{Reason: "insert-in-handler needs an except or loop site"}
	}
	text, err := fx.statement(st)
	if err != nil {
		return err
	}
	for _, h := range handlers {
		var body *node
		for _, c := range h.NamedKids() {
			if c.Kind() == "block" {
				body = c
			}
		}
		if body == nil {
			return fixspec.NotApplicable{Reason: "the handler has no body"}
		}
		var stmts []*node
		for _, c := range body.NamedKids() {
			if c.Kind() != "comment" {
				stmts = append(stmts, c)
			}
		}
		if len(stmts) == 0 || stmts[0].Row() == h.Row() {
			return fixspec.NotApplicable{Reason: "the handler is written on one line"}
		}
		indent := fx.indentOf(int(stmts[0].StartByte()))
		last := stmts[len(stmts)-1]
		switch last.Kind() {
		case "pass_statement", "continue_statement", "return_statement", "raise_statement", "break_statement":
			if !fx.startsLine(last) {
				return fixspec.NotApplicable{Reason: "the handler's last statement shares a line"}
			}
			fx.insert(fx.lineStart(int(last.StartByte())), indent+text+fx.marker+"\n")
		default:
			fx.insert(fx.lineEnd(int(last.EndByte())), "\n"+indent+text+fx.marker)
		}
	}
	return nil
}

// loopHandlers returns the except clauses of try statements that belong to
// loop and keep it going (no raise, return or break).
func loopHandlers(loop *node) []*node {
	var out []*node
	body := loop.ChildByFieldName("body")
	if body == nil {
		return nil
	}
	var walk func(*node)
	walk = func(n *node) {
		switch n.Kind() {
		case "function_definition", "class_definition", "lambda", "for_statement", "while_statement":
			return
		case "except_clause", "except_group_clause":
			if !exits(n) {
				out = append(out, n)
			}
		}
		for _, c := range n.NamedKids() {
			walk(c)
		}
	}
	walk(body)
	return out
}

func exits(n *node) bool {
	switch n.Kind() {
	case "raise_statement", "return_statement", "break_statement":
		return true
	case "function_definition", "class_definition", "lambda", "for_statement", "while_statement":
		return false
	}
	for _, c := range n.NamedKids() {
		if exits(c) {
			return true
		}
	}
	return false
}

func (fx *fixer) insertBefore(st fixspec.Step) error {
	if !fx.startsLine(fx.node) {
		return fixspec.NotApplicable{Reason: "the code shares its line with other code"}
	}
	text, err := fx.statement(st)
	if err != nil {
		return err
	}
	ls := fx.lineStart(int(fx.node.StartByte()))
	fx.insert(ls, fx.indentOf(ls)+text+fx.marker+"\n")
	return nil
}

// addImports adds missing module-level imports after the last one.
func (fx *fixer) addImports() error {
	if len(fx.imports) == 0 {
		return nil
	}
	bound := map[string]string{} // bound name -> the import that binds it
	var lastImport *node
	var docstring *node
	for i, st := range fx.root.NamedKids() {
		switch st.Kind() {
		case "import_statement", "import_from_statement", "future_import_statement":
			lastImport = st
			for _, im := range splitImports(st, fx.src) {
				bound[bindingOf(im)] = im
			}
		case "expression_statement":
			if i == 0 && len(st.NamedKids()) == 1 && st.NamedKids()[0].Kind() == "string" {
				docstring = st
			}
		}
	}
	var add []string
	seen := map[string]bool{}
	for _, im := range fx.imports {
		if seen[im] {
			continue
		}
		seen[im] = true
		name := bindingOf(im)
		if cur, ok := bound[name]; ok {
			if cur == im {
				continue
			}
			return fixspec.NotApplicable{Reason: fmt.Sprintf("the name %q is already imported from elsewhere", name)}
		}
		add = append(add, im)
	}
	if len(add) == 0 {
		return nil
	}
	sort.Strings(add)
	lines := make([]string, len(add))
	for i, im := range add {
		lines[i] = im + fx.marker
	}
	switch {
	case lastImport != nil:
		fx.insert(fx.lineEnd(int(lastImport.EndByte())), "\n"+strings.Join(lines, "\n"))
	case docstring != nil:
		fx.insert(fx.lineEnd(int(docstring.EndByte())), "\n"+strings.Join(lines, "\n"))
	default:
		fx.insert(0, strings.Join(lines, "\n")+"\n")
	}
	return nil
}

// bindingOf returns the name an import line binds.
func bindingOf(im string) string {
	f := strings.Fields(im)
	if len(f) >= 4 && f[len(f)-2] == "as" {
		return f[len(f)-1]
	}
	if f[0] == "from" {
		return f[len(f)-1]
	}
	return strings.SplitN(f[1], ".", 2)[0]
}

// splitImports turns one import statement into single imports, e.g.
// "import a, b as c" -> ["import a", "import b as c"].
func splitImports(st *node, src []byte) []string {
	text := strings.Join(strings.Fields(st.Utf8Text(src)), " ")
	var out []string
	if strings.HasPrefix(text, "from ") {
		mod, rest, _ := strings.Cut(strings.TrimPrefix(text, "from "), " import ")
		rest = strings.Trim(rest, "() ")
		for _, part := range strings.Split(rest, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, "from "+mod+" import "+part)
			}
		}
		return out
	}
	for _, part := range strings.Split(strings.TrimPrefix(text, "import "), ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, "import "+part)
		}
	}
	return out
}
