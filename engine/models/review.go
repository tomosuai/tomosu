// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

// Review asks the customer's own model to look for reliability risks in
// functions when the rules found nothing to report. The model is a fallback
// for the rules, not a replacement: it is told to classify what it finds into
// the categories of the rules matrix, but it is not limited to the patterns
// the implemented checks detect.
//
// Many functions go in one request (see Pack): each is a numbered block, and
// the model answers with one list whose items name the function they belong
// to. Like Draft, a review is off unless a provider is configured, sends only
// what ReviewBatchInput holds, and never sees a check's detection logic
// (there is no field to carry it). Everything the model answers is untrusted
// input: it is parsed as JSON and every field is validated against the
// function it names and capped before the engine uses it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Category is a reliability category from the loaded rules matrix. Its ID,
// name and description are public text, never detection logic.
type Category struct {
	ID       string
	Name     string
	Prevents string
}

// ReviewFunction is one function in a review request.
type ReviewFunction struct {
	// ID identifies the function in the request and in the answer. IDs must
	// be unique within a request.
	ID       int
	Language string
	Path     string
	Imports  string // the file's import lines
	Function string // the function to review, verbatim
}

// ReviewBatchInput is everything one review request may carry.
type ReviewBatchInput struct {
	Functions  []ReviewFunction
	Categories []Category // the categories a risk may be filed under
	// Evidence, when set, is a redacted summary of what production shows
	// (a runtime signal and the evidence that pointed at these functions).
	// The review then looks for the code causing it.
	Evidence string
}

// ReviewInput is a review request for a single function.
type ReviewInput struct {
	Language   string
	Path       string
	Imports    string     // the file's import lines
	Function   string     // the function to review, verbatim
	Categories []Category // the categories a risk may be filed under
}

func (in ReviewInput) batch() ReviewBatchInput {
	return ReviewBatchInput{
		Functions:  []ReviewFunction{{ID: 1, Language: in.Language, Path: in.Path, Imports: in.Imports, Function: in.Function}},
		Categories: in.Categories,
	}
}

// Limits on what a review may return. The model's words are shown to a
// person, so they are kept short.
const (
	// MaxSuggestions is the most risks accepted for one function.
	MaxSuggestions = 3
	maxTitleRunes  = 120
	maxTextRunes   = 600

	// reviewAnswerAllowance is the estimated reply size, in tokens, counted
	// against a request's budget for each function in it.
	reviewAnswerAllowance = 300
	// reviewBlockOverhead is the estimated size of a function block's own
	// header lines.
	reviewBlockOverhead = 40
)

// Suggestion is one validated risk a model found.
type Suggestion struct {
	Category       string // an ID from the request's categories
	Line           int    // 1-based, within the function
	EndLine        int    // last line of the risky code, within the function (>= Line)
	Quote          string // the code the risk is about, as the model saw it (redacted)
	Title          string
	Risk           string
	Recommendation string
	// Severity is the agent's own rating: critical, high, low, or "" when
	// it gave none (the category's weight is used then).
	Severity string
}

// BatchSuggestion is a Suggestion together with the function it is about.
type BatchSuggestion struct {
	Function int // ReviewFunction.ID
	Suggestion
}

// ReviewOverhead estimates, in tokens, what every review request carries
// before any function: the instructions and the category list.
func ReviewOverhead(cats []Category) int {
	system, _ := ReviewBatchPrompt(ReviewBatchInput{Categories: cats})
	return EstimateTokens(system)
}

// ReviewFunctionCost estimates, in tokens, what one function adds to a
// review request, including its share of the reply.
func ReviewFunctionCost(f ReviewFunction) int {
	return EstimateTokens(f.Imports) + EstimateTokens(numbered(f.Function)) + reviewBlockOverhead + reviewAnswerAllowance
}

// ReviewPrompt builds the instruction and the user message for one function.
func ReviewPrompt(in ReviewInput) (system, user string) { return ReviewBatchPrompt(in.batch()) }

// ReviewBatchPrompt builds the instruction and the user message for a batch.
// The categories are listed in ID order so the same rules produce the same
// request. Code is redacted and every line is numbered (from 1 in each
// function), so the line a model reports can be checked against the function.
func ReviewBatchPrompt(in ReviewBatchInput) (system, user string) {
	cats := append([]Category(nil), in.Categories...)
	sort.Slice(cats, func(i, j int) bool { return cats[i].ID < cats[j].ID })
	var s strings.Builder
	s.WriteString("You are a production-reliability reviewer. You will see numbered functions from a codebase, each in its own block. " +
		"Report concrete reliability risks that could cause or worsen an outage. " +
		"Classify each risk into exactly one of these categories (use its id). " +
		"The categories are a taxonomy, not a checklist: report any real risk that fits one of them, even if it is not a common pattern.\n")
	for _, c := range cats {
		fmt.Fprintf(&s, "- %s %s", c.ID, c.Name)
		if c.Prevents != "" {
			fmt.Fprintf(&s, ": %s", c.Prevents)
		}
		s.WriteString("\n")
	}
	fmt.Fprintf(&s, "Do not report style, naming, formatting, security-only or micro-performance issues. "+
		"Do not invent problems: every item must point at a line of the function it is about, and the lines of each function are numbered from 1. "+
		"Judge each function on its own. If there is nothing to report, return []. "+
		"Reply with only a JSON array. Each item: "+
		`{"function": <the function number>, "category": "<id from the list>", "line": <the line number shown>, "end_line": <last line>, `+
		`"quote": "<code on those lines>", "title": "<short name>", `+
		`"risk": "<why this fails in production>", "recommendation": "<what to change, concretely>", "severity": "critical|high|low"}. `+
		"Severity: critical = outage, data loss, duplicate payments or exposed data in normal use; high = fails under real load or a dependency failure; low = rare or minor. "+
		"At most %d items per function.", MaxSuggestions)
	if strings.TrimSpace(in.Evidence) != "" {
		s.WriteString(" Production is showing the problem described under PRODUCTION EVIDENCE, and these functions are where the evidence points. " +
			"Find the code most likely causing it and report that first; report only risks that could cause or worsen it.")
	}
	system = withOverride("review", s.String())

	r := &Redactor{}
	var u strings.Builder
	if ev := strings.TrimSpace(in.Evidence); ev != "" {
		fmt.Fprintf(&u, "### PRODUCTION EVIDENCE\n%s\n\n", r.Redact(ev))
	}
	for _, f := range in.Functions {
		fmt.Fprintf(&u, "### FUNCTION %d\n", f.ID)
		fmt.Fprintf(&u, "Language: %s\n", f.Language)
		if f.Path != "" {
			fmt.Fprintf(&u, "File: %s\n", f.Path)
		}
		if strings.TrimSpace(f.Imports) != "" {
			fmt.Fprintf(&u, "\nThe file's imports:\n```\n%s\n```\n", r.Redact(f.Imports))
		}
		fmt.Fprintf(&u, "\nThe function to review (each line starts with its number):\n```\n%s\n```\n\n", numbered(r.Redact(f.Function)))
	}
	return system, strings.TrimRight(u.String(), "\n") + "\n"
}

// numbered prefixes every line with its 1-based number.
func numbered(code string) string {
	lines := strings.Split(strings.TrimRight(code, "\n"), "\n")
	var b strings.Builder
	for i, l := range lines {
		fmt.Fprintf(&b, "%d: %s\n", i+1, l)
	}
	return strings.TrimRight(b.String(), "\n")
}

// Review asks the configured provider to review one function and returns the
// risks that pass validation. A reply that is not the requested JSON is an
// error; items inside it that fail validation are dropped.
func Review(ctx context.Context, cfg Config, in ReviewInput, client *http.Client) ([]Suggestion, error) {
	got, err := ReviewBatch(ctx, cfg, in.batch(), client)
	if err != nil {
		return nil, err
	}
	out := make([]Suggestion, 0, len(got))
	for _, g := range got {
		out = append(out, g.Suggestion)
	}
	return out, nil
}

// ReviewBatch asks the configured provider to review several functions in one
// request and returns the risks that pass validation, each tied to its
// function. A reply that is not the requested JSON is an error; items inside
// it that fail validation are dropped.
func ReviewBatch(ctx context.Context, cfg Config, in ReviewBatchInput, client *http.Client) ([]BatchSuggestion, error) {
	if len(in.Functions) == 0 {
		return nil, nil
	}
	system, user := ReviewBatchPrompt(in)
	cfg.MaxOutputTokens = outputBudget(len(in.Functions) * reviewAnswerAllowance)
	reply, err := complete(ctx, cfg, client, system, user)
	if err != nil {
		return nil, err
	}
	return ParseBatchSuggestions(reply, in)
}

var errNoJSON = errors.New("the model's reply is not a JSON array")

// ParseSuggestions extracts the risks for one function from a model reply.
func ParseSuggestions(reply string, in ReviewInput) ([]Suggestion, error) {
	got, err := ParseBatchSuggestions(reply, in.batch())
	if err != nil {
		return nil, err
	}
	out := make([]Suggestion, 0, len(got))
	for _, g := range got {
		out = append(out, g.Suggestion)
	}
	return out, nil
}

// ParseBatchSuggestions extracts the JSON array from a model reply and keeps
// the items that name a function of the request, name a listed category,
// point at a line inside that function and carry a title, a risk and a
// recommendation. Text is stripped of control characters and capped. At most
// MaxSuggestions items are kept per function, with duplicates removed. When
// the request holds a single function, an item that omits "function" is taken
// to be about it.
func ParseBatchSuggestions(reply string, in ReviewBatchInput) ([]BatchSuggestion, error) {
	body := strings.TrimSpace(reply)
	if m := fence.FindStringSubmatch(body); m != nil {
		body = strings.TrimSpace(m[1])
	}
	start, end := strings.Index(body, "["), strings.LastIndex(body, "]")
	if start < 0 || end < start {
		return nil, errNoJSON
	}
	var raw []struct {
		Function       int    `json:"function"`
		Category       string `json:"category"`
		Line           int    `json:"line"`
		EndLine        int    `json:"end_line"`
		Quote          string `json:"quote"`
		Title          string `json:"title"`
		Risk           string `json:"risk"`
		Recommendation string `json:"recommendation"`
		Severity       string `json:"severity"`
	}
	if err := json.Unmarshal([]byte(body[start:end+1]), &raw); err != nil {
		return nil, fmt.Errorf("%w: %v", errNoJSON, err)
	}
	known := map[string]string{}
	for _, c := range in.Categories {
		known[strings.ToLower(strings.TrimSpace(c.ID))] = c.ID
	}
	lines := map[int]int{} // function id -> number of lines
	for _, f := range in.Functions {
		lines[f.ID] = strings.Count(strings.TrimRight(f.Function, "\n"), "\n") + 1
	}
	seen := map[string]bool{}
	perFunc := map[int]int{}
	var out []BatchSuggestion
	for _, r := range raw {
		fn := r.Function
		if fn == 0 && len(in.Functions) == 1 {
			fn = in.Functions[0].ID
		}
		n, ok := lines[fn]
		if !ok {
			continue
		}
		id, okCat := known[strings.ToLower(strings.TrimSpace(r.Category))]
		s := Suggestion{
			Category: id, Line: r.Line, EndLine: r.EndLine,
			Quote:          strings.TrimSpace(r.Quote),
			Title:          clean(r.Title, maxTitleRunes),
			Risk:           clean(r.Risk, maxTextRunes),
			Recommendation: clean(r.Recommendation, maxTextRunes),
			Severity:       normSeverity(r.Severity),
		}
		if s.EndLine == 0 {
			s.EndLine = s.Line
		}
		if utf8.RuneCountInString(s.Quote) > maxTextRunes {
			s.Quote = ""
		}
		if !okCat || s.Line < 1 || s.Line > n || s.EndLine < s.Line || s.EndLine > n || s.Title == "" || s.Risk == "" || s.Recommendation == "" {
			continue
		}
		key := fmt.Sprintf("%d|%s|%d|%s", fn, s.Category, s.Line, strings.ToLower(s.Title))
		if seen[key] || perFunc[fn] >= MaxSuggestions {
			continue
		}
		seen[key] = true
		perFunc[fn]++
		out = append(out, BatchSuggestion{Function: fn, Suggestion: s})
	}
	return out, nil
}

// normSeverity keeps critical, high or low, and drops anything else.
func normSeverity(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "critical", "high", "low":
		return s
	}
	return ""
}

// clean removes control characters, collapses whitespace and caps the length
// at max runes.
func clean(s string, max int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)), " ")
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max-1]) + "…"
	}
	return s
}
