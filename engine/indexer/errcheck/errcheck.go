// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package errcheck records which errors code tells apart: the HTTP statuses,
// gRPC codes, errno values, SQLSTATE codes and error types a function
// compares against, matches on or catches. Error-code rules read these facts
// to know whether a call's failures are handled by kind (a 429 waited on, a
// serialization failure retried, a NOT_FOUND not retried) or not at all.
//
// Facts, on every site:
//
//	file:           error_checks     every token checked anywhere in the file
//	function sites: error_checks     the tokens checked in that function
//	other sites:    fn_error_checks  the tokens checked in the enclosing
//	                                 function ([] at module level)
//
// Tokens are "<kind>:<value>":
//
//	http:429  http:5xx  http:raise_for_status
//	grpc:UNAVAILABLE
//	errno:ECONNRESET
//	sqlstate:40001
//	redis:MOVED
//	type:RateLimitError   (the last part of a caught or compared error type)
package errcheck

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/tsnode"
)

// grammar names the node kinds that hold error checks in one language.
type grammar struct {
	compare   map[string]bool   // comparison expressions
	operators map[string]bool   // comparison operators (binary expressions also hold && and ||)
	cases     map[string]string // case node kind -> field holding its pattern ("" = text before the body)
	switches  map[string]string // switch node kind -> field holding its subject
	catches   map[string]bool   // catch/except clauses: the text before the body
	calls     map[string]bool   // call expressions (errors.Is, isinstance, raise_for_status)
	bodyKinds map[string]bool   // body node kinds that end a clause's header
	functions map[string]bool   // function definitions (scopes)
}

var cmpOps = map[string]bool{"==": true, "===": true, "!=": true, "!==": true, "<": true, ">": true, "<=": true, ">=": true, "instanceof": true, "in": true, "not in": true, "is": true}

var grammars = map[string]grammar{
	"python": {
		compare:   map[string]bool{"comparison_operator": true},
		cases:     map[string]string{"case_clause": ""},
		switches:  map[string]string{"match_statement": "subject"},
		catches:   map[string]bool{"except_clause": true, "except_group_clause": true},
		calls:     map[string]bool{"call": true},
		bodyKinds: map[string]bool{"block": true},
	},
	"javascript": jsGrammar,
	"typescript": jsGrammar,
	"go": {
		compare:   map[string]bool{"binary_expression": true},
		operators: cmpOps,
		cases:     map[string]string{"expression_case": "value", "type_case": "type"},
		switches:  map[string]string{"expression_switch_statement": "value", "type_switch_statement": "value"},
		calls:     map[string]bool{"call_expression": true},
	},
	"rust": {
		compare:   map[string]bool{"binary_expression": true},
		operators: cmpOps,
		cases:     map[string]string{"match_arm": "pattern"},
		switches:  map[string]string{"match_expression": "value"},
		catches:   map[string]bool{"let_condition": true},
		calls:     map[string]bool{"call_expression": true},
		bodyKinds: map[string]bool{"block": true},
	},
}

var jsGrammar = grammar{
	compare:   map[string]bool{"binary_expression": true},
	operators: cmpOps,
	cases:     map[string]string{"switch_case": "value"},
	switches:  map[string]string{"switch_statement": "value"},
	calls:     map[string]bool{"call_expression": true},
}

var (
	statusRef   = regexp.MustCompile(`(?i)(status_?code|\bstatus\b|statuscode|\.status\(\)|http_?status|as_u16)`)
	statusInt   = regexp.MustCompile(`\b([1-5][0-9][0-9])\b`)
	caseInt     = regexp.MustCompile(`(?:^|case\s+|[,|]\s*)([1-5][0-9][0-9])\b`)
	goHTTPConst = regexp.MustCompile(`\bhttp\.Status([A-Z][A-Za-z]+)\b`)
	pyHTTPEnum  = regexp.MustCompile(`\bHTTPStatus\.([A-Z_]+)\b`)
	httpNumName = regexp.MustCompile(`\bHTTP_([1-5][0-9][0-9])_[A-Z_]+\b`)
	reqCodes    = regexp.MustCompile(`\bcodes\.([a-z_]+)\b`)
	rsStatus    = regexp.MustCompile(`\bStatusCode::([A-Z_]+)\b`)
	raiseStatus = regexp.MustCompile(`\.raise_for_status\(`)
	// Retry policies name the errors they retry: tenacity's
	// retry_if_exception_type(...), backoff.on_exception(...).
	retryOn = regexp.MustCompile(`^(?:[\w.]+\.)?(retry_if_exception_type|retry_if_not_exception_type|on_exception|retry_on_exception)\(`)
	// Rust http status classes: resp.status().is_success() and friends.
	rsStatusClass = regexp.MustCompile(`\.(is_success|is_client_error|is_server_error)\(\)`)

	grpcPy   = regexp.MustCompile(`\bStatusCode\.([A-Z_]+)\b`)
	grpcGo   = regexp.MustCompile(`\bcodes\.([A-Z][A-Za-z]+)\b`)
	grpcJS   = regexp.MustCompile(`\b(?:grpc\.)?[sS]tatus\.([A-Z_]{3,})\b`)
	grpcRust = regexp.MustCompile(`\bCode::([A-Z][A-Za-z]+)\b`)

	errnoName = regexp.MustCompile(`\b(?:errno|syscall|unix|os)\.(E[A-Z]{3,})\b`)
	errnoStr  = regexp.MustCompile(`['"](E[A-Z]{4,}|ENOTFOUND|EAI_AGAIN)['"]`)
	rsKind    = regexp.MustCompile(`\bErrorKind::([A-Z][A-Za-z]+)\b`)

	sqlStr    = regexp.MustCompile(`['"]([0-9][0-9A-Z][0-9A-Z]{3})['"]`)
	sqlNames  = regexp.MustCompile(`\b(?:errorcodes|pgerrcode|pgcode)\.([A-Za-z_]+)\b`)
	redisResp = regexp.MustCompile(`['"](MOVED|ASK|LOADING|BUSY|TRYAGAIN|CLUSTERDOWN|READONLY|NOSCRIPT|OOM|WRONGTYPE|EXECABORT)\b`)

	typeName = regexp.MustCompile(`\b([A-Z][A-Za-z0-9]*(?:Error|Exception|Exceeded|Timeout|Failure|Violation|Detected|Unavailable|NotAvailable|Refused|Reset|Canceled|Cancelled|NotFound|Conflict|Denied|Exhausted))\b`)
	goErrVar = regexp.MustCompile(`\b(?:[a-z][a-z0-9]*\.)?(Err[A-Z][A-Za-z0-9]*)\b`)
)

// Annotate adds error_checks and fn_error_checks to every site of f, from
// the parse tree root of the same source.
func Annotate(f *indexer.File, root *tsnode.Node, src []byte, lang string) {
	g, ok := grammars[lang]
	if !ok || root == nil {
		return
	}
	type found struct {
		line   int
		tokens []string
	}
	var all []found
	// A decorator's checks (a retry policy naming the errors it retries)
	// belong to the function it decorates, which starts below it.
	decorated := 0
	add := func(n *tsnode.Node, text string, tokens []string) {
		if len(tokens) > 0 {
			line := int(n.Row()) + 1
			if decorated > 0 {
				line = decorated
			}
			all = append(all, found{line, tokens})
		}
	}
	var walk func(n *tsnode.Node)
	walk = func(n *tsnode.Node) {
		k := n.Kind()
		if k == "decorator" && decorated == 0 && n.Parent() != nil {
			if def := n.Parent().ChildByFieldName("definition"); def != nil {
				decorated = int(def.Row()) + 1
				defer func() { decorated = 0 }()
			}
		}
		switch {
		case g.compare[k]:
			if g.operators == nil || g.operators[operator(n, src)] {
				t := n.Utf8Text(src)
				add(n, t, tokensOf(t, true, lang))
			}
		case g.catches[k]:
			t := header(n, src, g)
			add(n, t, append(tokensOf(t, false, lang), caughtTypes(t, lang)...))
		case g.calls[k]:
			t := n.Utf8Text(src)
			if callChecks(t) {
				head := t
				if i := strings.IndexByte(head, '\n'); i > 0 {
					head = head[:i]
				}
				add(n, head, tokensOf(head, false, lang))
			}
		}
		if field, ok := g.switches[k]; ok {
			if subj := n.ChildByFieldName(field); subj != nil && statusRef.MatchString(subj.Utf8Text(src)) {
				for _, c := range descendants(n, g) {
					for _, m := range caseInt.FindAllStringSubmatch(caseText(c, src, g), -1) {
						all = append(all, found{int(c.Row()) + 1, []string{"http:" + m[1]}})
					}
				}
			}
		}
		if field, ok := g.cases[k]; ok {
			t := caseText(n, src, g)
			if field == "" || n.ChildByFieldName(field) != nil {
				add(n, t, tokensOf(t, false, lang))
			}
		}
		for _, c := range n.Kids() {
			walk(c)
		}
	}
	walk(root)

	// Function sites own the tokens on their lines; the innermost wins.
	type span struct {
		site       *indexer.Site
		start, end int
		tokens     map[string]bool
	}
	var fns []*span
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind == indexer.SiteFunction {
			end := s.EndLine
			if end < s.Line {
				end = s.Line
			}
			fns = append(fns, &span{site: s, start: s.Line, end: end, tokens: map[string]bool{}})
		}
	}
	innermost := func(line int) *span {
		var best *span
		for _, sp := range fns {
			if line >= sp.start && line <= sp.end && (best == nil || sp.end-sp.start < best.end-best.start) {
				best = sp
			}
		}
		return best
	}
	for _, fd := range all {
		if sp := innermost(fd.line); sp != nil {
			for _, t := range fd.tokens {
				sp.tokens[t] = true
			}
		}
	}
	file := map[string]bool{}
	for _, fd := range all {
		for _, t := range fd.tokens {
			file[t] = true
		}
	}
	if f.Facts == nil {
		f.Facts = map[string]any{}
	}
	f.Facts["error_checks"] = sorted(file)
	lists := map[*indexer.Site][]any{}
	for _, sp := range fns {
		lists[sp.site] = sorted(sp.tokens)
		sp.site.Facts["error_checks"] = lists[sp.site]
	}
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind == indexer.SiteFunction {
			continue
		}
		var l []any
		if sp := innermost(s.Line); sp != nil {
			l = lists[sp.site]
		}
		if l == nil {
			l = []any{}
		}
		s.Facts["fn_error_checks"] = l
	}
}

// messageCheck is a call that tests an error's message text: a Redis reply
// starts with its code ("TRYAGAIN ..."), so code tells those errors apart
// by prefix or substring. Only known codes in the literal become tokens.
var messageCheck = regexp.MustCompile(`\.(startsWith|includes|startswith|starts_with|contains)\(\s*['"]|^strings\.(HasPrefix|Contains)\(`)

func callChecks(t string) bool {
	head := t
	if i := strings.IndexByte(head, '\n'); i > 0 {
		head = head[:i]
	}
	if messageCheck.MatchString(head) {
		return true
	}
	return strings.HasPrefix(t, "errors.Is(") || strings.HasPrefix(t, "errors.As(") ||
		strings.HasPrefix(t, "isinstance(") || raiseStatus.MatchString(t) ||
		strings.Contains(t, ".is_status(") || strings.Contains(t, ".error_for_status(") ||
		retryOn.MatchString(t) || rsStatusClass.MatchString(t)
}

// operator is the text of a binary expression's operator.
func operator(n *tsnode.Node, src []byte) string {
	if op := n.ChildByFieldName("operator"); op != nil {
		return op.Utf8Text(src)
	}
	for _, c := range n.Kids() {
		if !c.IsNamed() {
			return c.Utf8Text(src)
		}
	}
	return ""
}

// header is a clause's text before its body.
func header(n *tsnode.Node, src []byte, g grammar) string {
	end := n.EndByte()
	for _, c := range n.Kids() {
		if g.bodyKinds[c.Kind()] {
			end = c.StartByte()
			break
		}
	}
	return string(src[n.StartByte():end])
}

// caseText is a case's pattern (its labels), without the body.
func caseText(n *tsnode.Node, src []byte, g grammar) string {
	if field := g.cases[n.Kind()]; field != "" {
		var parts []string
		for _, c := range n.Kids() {
			if c.Field() == field {
				parts = append(parts, c.Utf8Text(src))
			}
		}
		if len(parts) > 0 {
			return "case " + strings.Join(parts, ", ")
		}
	}
	return header(n, src, g)
}

// descendants are the case nodes under a switch, not under nested switches.
func descendants(n *tsnode.Node, g grammar) []*tsnode.Node {
	var out []*tsnode.Node
	var walk func(*tsnode.Node)
	walk = func(x *tsnode.Node) {
		for _, c := range x.Kids() {
			if _, sw := g.switches[c.Kind()]; sw {
				continue
			}
			if _, ok := g.cases[c.Kind()]; ok {
				out = append(out, c)
				continue
			}
			walk(c)
		}
	}
	walk(n)
	return out
}

// tokensOf reads the error tokens in one check's text. Bare status numbers
// count only in a comparison that names a status.
func tokensOf(t string, comparison bool, lang string) []string {
	set := map[string]bool{}
	if comparison && statusRef.MatchString(t) {
		rel := strings.ContainsAny(t, "<>") && !strings.Contains(t, "=>")
		for _, m := range statusInt.FindAllStringSubmatch(t, -1) {
			if rel && strings.HasSuffix(m[1], "00") {
				set["http:"+m[1][:1]+"xx"] = true
				continue
			}
			set["http:"+m[1]] = true
		}
	}
	for _, m := range goHTTPConst.FindAllStringSubmatch(t, -1) {
		if c, ok := httpByCamel[m[1]]; ok {
			set["http:"+strconv.Itoa(c)] = true
		}
	}
	for _, re := range []*regexp.Regexp{pyHTTPEnum, rsStatus} {
		for _, m := range re.FindAllStringSubmatch(t, -1) {
			if c, ok := httpBySnake[m[1]]; ok {
				set["http:"+strconv.Itoa(c)] = true
			}
		}
	}
	for _, m := range httpNumName.FindAllStringSubmatch(t, -1) {
		set["http:"+m[1]] = true
	}
	if lang == "python" {
		for _, m := range reqCodes.FindAllStringSubmatch(t, -1) {
			if c, ok := httpBySnake[strings.ToUpper(m[1])]; ok {
				set["http:"+strconv.Itoa(c)] = true
			}
		}
	}
	if raiseStatus.MatchString(t) || strings.Contains(t, ".error_for_status(") {
		set["http:raise_for_status"] = true
	}
	for _, m := range rsStatusClass.FindAllStringSubmatch(t, -1) {
		set[map[string]string{"is_success": "http:2xx", "is_client_error": "http:4xx", "is_server_error": "http:5xx"}[m[1]]] = true
	}
	grpc := func(re *regexp.Regexp, camel bool) {
		for _, m := range re.FindAllStringSubmatch(t, -1) {
			name := m[1]
			if camel {
				name = snake(name)
			}
			if grpcCodes[name] {
				set["grpc:"+name] = true
			}
		}
	}
	switch lang {
	case "python":
		grpc(grpcPy, false)
	case "go":
		grpc(grpcGo, true)
	case "javascript", "typescript":
		grpc(grpcJS, false)
	case "rust":
		grpc(grpcRust, true)
	}
	for _, m := range errnoName.FindAllStringSubmatch(t, -1) {
		set["errno:"+m[1]] = true
	}
	for _, m := range errnoStr.FindAllStringSubmatch(t, -1) {
		set["errno:"+m[1]] = true
	}
	for _, m := range rsKind.FindAllStringSubmatch(t, -1) {
		if e, ok := errnoByKind[m[1]]; ok {
			set["errno:"+e] = true
		}
	}
	for _, m := range sqlStr.FindAllStringSubmatch(t, -1) {
		if sqlStates[m[1]] != "" {
			set["sqlstate:"+m[1]] = true
		}
	}
	for _, m := range sqlNames.FindAllStringSubmatch(t, -1) {
		if c, ok := sqlByName[strings.ToLower(strings.ReplaceAll(m[1], "_", ""))]; ok {
			set["sqlstate:"+c] = true
		}
	}
	for _, m := range redisResp.FindAllStringSubmatch(t, -1) {
		set["redis:"+m[1]] = true
	}
	for _, m := range typeName.FindAllStringSubmatch(t, -1) {
		if _, isStatus := httpByCamel[strings.TrimPrefix(m[1], "Status")]; isStatus && strings.HasPrefix(m[1], "Status") {
			continue // http.StatusNotFound is a status, not an error type
		}
		set["type:"+m[1]] = true
		if e, ok := errnoByException[m[1]]; ok {
			set["errno:"+e] = true
		}
		if c, ok := sqlByName[strings.ToLower(m[1])]; ok {
			set["sqlstate:"+c] = true
		}
	}
	if lang == "go" {
		for _, m := range goErrVar.FindAllStringSubmatch(t, -1) {
			set["type:"+m[1]] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}

// caughtTypes are the type names an except clause lists: anything it names
// is an error type, whatever the name ends with (LockNotAvailable).
var capName = regexp.MustCompile(`\b([A-Z][A-Za-z0-9_]*)\b`)

func caughtTypes(t, lang string) []string {
	if lang != "python" {
		return nil
	}
	var out []string
	for _, m := range capName.FindAllStringSubmatch(t, -1) {
		out = append(out, "type:"+m[1])
		if e, ok := errnoByException[m[1]]; ok {
			out = append(out, "errno:"+e)
		}
		if c, ok := sqlByName[strings.ToLower(m[1])]; ok {
			out = append(out, "sqlstate:"+c)
		}
	}
	return out
}

func sorted(m map[string]bool) []any {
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

// snake turns DeadlineExceeded into DEADLINE_EXCEEDED.
func snake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return strings.ToUpper(b.String())
}
