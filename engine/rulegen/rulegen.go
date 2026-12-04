// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package rulegen builds a rule from a few plain answers: what it is called,
// what it catches, which calls it looks at and when they are a problem, how
// to fix it, and one bad and one good example. The result is the same
// check.yaml (and tests/ folder) a hand-written rule has, so it can be
// edited, tested and contributed like any other.
package rulegen

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Patterns: when a call is a problem.
const (
	MissingArg    = "missing-arg"    // called without a keyword argument
	InLoop        = "in-loop"        // called inside a loop
	ResultIgnored = "result-ignored" // its result is thrown away
	OutsideTry    = "outside-try"    // not inside a try block
	AnyCall       = "any-call"       // every call
	Custom        = "custom"         // the user's own CEL condition
)

// Patterns lists the choices, with their words, for forms and help.
var Patterns = []struct{ Key, Label string }{
	{MissingArg, "is called without a certain argument"},
	{InLoop, "is called inside a loop"},
	{ResultIgnored, "is called and its result is ignored"},
	{OutsideTry, "is called outside a try block"},
	{AnyCall, "is called at all"},
	{Custom, "matches my own condition (CEL, for experts)"},
}

// Severities map to the rule's weight, which sets the finding's severity.
var Severities = []struct {
	Key    string
	Weight float64
}{{"Critical", 0.9}, {"High", 0.75}, {"Low", 0.6}}

// Spec is the answers.
type Spec struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Risk     string `json:"risk"`
	Prevents string `json:"prevents,omitempty"`
	Fix      string `json:"fix"`
	Severity string `json:"severity"`
	Pattern  string `json:"pattern"`
	// Calls are function names, comma-separated; "requests.*" matches every
	// function of requests.
	Calls string `json:"calls,omitempty"`
	// Arg is the keyword argument for MissingArg; ArgValue, when set, makes
	// a drop-in fix that adds it.
	Arg      string `json:"arg,omitempty"`
	ArgValue string `json:"arg_value,omitempty"`
	// Target and Condition are for Custom.
	Target    string `json:"target,omitempty"`
	Condition string `json:"condition,omitempty"`
	Bad       string `json:"bad"`
	Good      string `json:"good,omitempty"`
}

var idRe = regexp.MustCompile(`^[0-9A-Za-z]{1,4}\.[a-z0-9][a-z0-9-]{1,60}(\.[a-z0-9-]+)*$`)
var argRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.([A-Za-z_][A-Za-z0-9_]*|\*))*$`)

// Slug turns a name into an id part.
func Slug(s string) string {
	s = strings.ToLower(s)
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 48 {
		s = strings.Trim(s[:48], "-")
	}
	return s
}

// IDFor is the rule id for a spec: the one given, or category.slug(name).
func IDFor(s Spec) string {
	if s.ID != "" {
		return s.ID
	}
	return strings.TrimSpace(s.Category) + "." + Slug(s.Name)
}

// CallsRegex turns "requests.get, httpx.*" into an anchored expression.
func CallsRegex(calls string) (string, error) {
	var alts []string
	for _, c := range strings.Split(calls, ",") {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !nameRe.MatchString(c) {
			return "", fmt.Errorf("%q is not a function name (use names like requests.post or requests.*)", c)
		}
		alts = append(alts, strings.ReplaceAll(regexp.QuoteMeta(c), `\*`, `[A-Za-z0-9_.]+`))
	}
	if len(alts) == 0 {
		return "", errors.New("name at least one function, for example requests.post")
	}
	sort.Strings(alts)
	return "^(" + strings.Join(alts, "|") + ")$", nil
}

// Check checks the answers.
func (s Spec) Check() []string {
	var p []string
	if strings.TrimSpace(s.Name) == "" {
		p = append(p, "give the rule a name")
	}
	if !regexp.MustCompile(`^[0-9A-Za-z]{1,4}$`).MatchString(strings.TrimSpace(s.Category)) {
		p = append(p, "choose a category")
	}
	if id := IDFor(s); !idRe.MatchString(id) {
		p = append(p, fmt.Sprintf("the id %q must look like 01.my-rule", id))
	}
	if strings.TrimSpace(s.Risk) == "" {
		p = append(p, "say what can go wrong (risk)")
	}
	if strings.TrimSpace(s.Fix) == "" {
		p = append(p, "say how to fix it")
	}
	switch s.Pattern {
	case Custom:
		if strings.TrimSpace(s.Condition) == "" {
			p = append(p, "write the condition")
		}
	case MissingArg, InLoop, ResultIgnored, OutsideTry, AnyCall:
		if _, err := CallsRegex(s.Calls); err != nil {
			p = append(p, err.Error())
		}
		if s.Pattern == MissingArg && !argRe.MatchString(strings.TrimSpace(s.Arg)) {
			p = append(p, "name the argument that must be there, for example timeout")
		}
	default:
		p = append(p, "choose when a call is a problem")
	}
	if strings.TrimSpace(s.Bad) == "" {
		p = append(p, "paste a short example of code the rule should flag")
	}
	return p
}

func weight(sev string) float64 {
	for _, x := range Severities {
		if strings.EqualFold(x.Key, sev) {
			return x.Weight
		}
	}
	return 0.75
}

// condition builds the CEL condition and target.
func (s Spec) condition() (target, cond string, params map[string]string, err error) {
	if s.Pattern == Custom {
		return firstNonEmpty(s.Target, "call"), strings.TrimSpace(s.Condition), nil, nil
	}
	re, err := CallsRegex(s.Calls)
	if err != nil {
		return "", "", nil, err
	}
	base := "!site.is_decorator && site.callee.matches(params.calls)"
	switch s.Pattern {
	case MissingArg:
		cond = base + " && !site.has_kwargs_splat && !(\"" + strings.TrimSpace(s.Arg) + "\" in site.kwargs)"
	case InLoop:
		cond = base + " && site.loop_depth > 0"
	case ResultIgnored:
		cond = base + " && site.discarded"
	case OutsideTry:
		cond = base + " && !site.in_try"
	default:
		cond = base
	}
	return "call", cond, map[string]string{"calls": re}, nil
}

// Build returns the rule's check.yaml and its example files (paths relative
// to the rule folder). bad and good are written as they are; MarkBad adds
// the markers the tests need once the flagged lines are known.
func Build(s Spec) (string, map[string]string, error) {
	if p := s.Check(); len(p) > 0 {
		return "", nil, errors.New(strings.Join(p, "; "))
	}
	target, cond, params, err := s.condition()
	if err != nil {
		return "", nil, err
	}
	detect := map[string]any{"analyzer": "cel", "target": target, "condition": cond}
	if len(params) > 0 {
		detect["params"] = params
	}
	rem := map[string]any{"summary": strings.TrimSpace(s.Fix)}
	if s.Pattern == MissingArg && strings.TrimSpace(s.ArgValue) != "" {
		rem["fix"] = map[string]any{"steps": []any{map[string]any{"action": "add-kwarg", "kwarg": strings.TrimSpace(s.Arg),
			"values": []any{map[string]string{"when": ".", "value": strings.TrimSpace(s.ArgValue)}}}}}
	}
	check := map[string]any{
		"id": IDFor(s), "category": strings.TrimSpace(s.Category), "kind": "pre-merge", "name": strings.TrimSpace(s.Name),
		"version": 1, "status": "shadow", "tier": "unassigned", "contributor": "local", "weight": weight(s.Severity),
		"scope": map[string]any{"languages": []string{"python"}}, "detect": detect,
		"risk": strings.TrimSpace(s.Risk), "remediation": rem,
	}
	if p := strings.TrimSpace(s.Prevents); p != "" {
		check["prevents"] = p
	}
	b, err := yaml.Marshal(map[string]any{"checks": []any{orderedCheck(check)}})
	if err != nil {
		return "", nil, err
	}
	head := "# Made with the rule builder. Edit it like any rule; it stays in shadow\n# (evaluated, never shown) until you set status: active.\n"
	files := map[string]string{"tests/positive/example.py": s.Bad}
	if strings.TrimSpace(s.Good) != "" {
		files["tests/negative/example.py"] = s.Good
	}
	return head + string(b), files, nil
}

// orderedCheck keeps the familiar key order in the YAML.
func orderedCheck(m map[string]any) *yaml.Node {
	order := []string{"id", "category", "kind", "name", "version", "status", "tier", "contributor", "weight", "scope", "detect", "risk", "prevents", "remediation"}
	n := &yaml.Node{Kind: yaml.MappingNode}
	for _, k := range order {
		v, ok := m[k]
		if !ok {
			continue
		}
		var vn yaml.Node
		_ = vn.Encode(v)
		if k == "detect" {
			// The condition reads better as a block.
			for i := 0; i+1 < len(vn.Content); i += 2 {
				if vn.Content[i].Value == "condition" {
					vn.Content[i+1].Style = yaml.LiteralStyle
				}
			}
		}
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, &vn)
	}
	return n
}

// Marker is what the tests look for on a line the rule must flag.
const Marker = "# expect-finding"

// MarkBad adds the marker to the given 1-based lines of src.
func MarkBad(src string, lines []int) string {
	want := map[int]bool{}
	for _, l := range lines {
		want[l] = true
	}
	ls := strings.Split(src, "\n")
	for i := range ls {
		if want[i+1] && !strings.Contains(ls[i], Marker) {
			ls[i] = strings.TrimRight(ls[i], " \t") + "  " + Marker
		}
	}
	return strings.Join(ls, "\n")
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
