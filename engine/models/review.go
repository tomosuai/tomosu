package models

// Review asks the customer's own model to look for reliability risks in one
// function when the rules found nothing to report. The model is a fallback
// for the rules, not a replacement: it is told to classify what it finds into
// the categories of the rules matrix, but it is not limited to the patterns
// the implemented checks detect.
//
// Like Draft, a review is off unless a provider is configured, sends only
// what ReviewInput holds, and never sees a check's detection logic (there is
// no field to carry it). Everything the model answers is untrusted input:
// it is parsed as JSON and every field is validated and capped before the
// engine uses it.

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

// ReviewInput is everything a review request may carry.
type ReviewInput struct {
	Language   string
	Path       string
	Imports    string     // the file's import lines
	Function   string     // the function to review, verbatim
	Categories []Category // the categories a risk may be filed under
}

// Limits on what a review may return. The model's words are shown to a
// person, so they are kept short.
const (
	// MaxSuggestions is the most risks accepted for one function.
	MaxSuggestions = 3
	maxTitleRunes  = 120
	maxTextRunes   = 600
)

// Suggestion is one validated risk a model found.
type Suggestion struct {
	Category       string // an ID from ReviewInput.Categories
	Line           int    // 1-based, within ReviewInput.Function
	Title          string
	Risk           string
	Recommendation string
}

// ReviewPrompt builds the instruction and the user message. The categories
// are listed in ID order so the same rules produce the same request. Code is
// redacted and every line is numbered, so the line a model reports can be
// checked against the function.
func ReviewPrompt(in ReviewInput) (system, user string) {
	cats := append([]Category(nil), in.Categories...)
	sort.Slice(cats, func(i, j int) bool { return cats[i].ID < cats[j].ID })
	var s strings.Builder
	s.WriteString("You are a production-reliability reviewer. You will see one function from a codebase. " +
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
		"Do not invent problems: every item must point at a line of the function, and the lines are numbered. "+
		"If there is nothing to report, return []. "+
		"Reply with only a JSON array. Each item: "+
		`{"category": "<id from the list>", "line": <the line number shown>, "title": "<short name>", `+
		`"risk": "<why this fails in production>", "recommendation": "<what to change, concretely>"}. `+
		"At most %d items.", MaxSuggestions)
	system = s.String()

	var u strings.Builder
	fmt.Fprintf(&u, "Language: %s\n", in.Language)
	if in.Path != "" {
		fmt.Fprintf(&u, "File: %s\n", in.Path)
	}
	if strings.TrimSpace(in.Imports) != "" {
		fmt.Fprintf(&u, "\nThe file's imports:\n```\n%s\n```\n", Redact(in.Imports))
	}
	fmt.Fprintf(&u, "\nThe function to review (each line starts with its number):\n```\n%s\n```\n", numbered(Redact(in.Function)))
	return system, u.String()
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
	system, user := ReviewPrompt(in)
	reply, err := complete(ctx, cfg, client, system, user)
	if err != nil {
		return nil, err
	}
	return ParseSuggestions(reply, in)
}

var errNoJSON = errors.New("the model's reply is not a JSON array")

// ParseSuggestions extracts the JSON array from a model reply and keeps the
// items that name a listed category, point at a line inside the function and
// carry a title, a risk and a recommendation. Text is stripped of control
// characters and capped. At most MaxSuggestions items are returned, with
// duplicates removed.
func ParseSuggestions(reply string, in ReviewInput) ([]Suggestion, error) {
	body := strings.TrimSpace(reply)
	if m := fence.FindStringSubmatch(body); m != nil {
		body = strings.TrimSpace(m[1])
	}
	start, end := strings.Index(body, "["), strings.LastIndex(body, "]")
	if start < 0 || end < start {
		return nil, errNoJSON
	}
	var raw []struct {
		Category       string `json:"category"`
		Line           int    `json:"line"`
		Title          string `json:"title"`
		Risk           string `json:"risk"`
		Recommendation string `json:"recommendation"`
	}
	if err := json.Unmarshal([]byte(body[start:end+1]), &raw); err != nil {
		return nil, fmt.Errorf("%w: %v", errNoJSON, err)
	}
	known := map[string]string{}
	for _, c := range in.Categories {
		known[strings.ToLower(strings.TrimSpace(c.ID))] = c.ID
	}
	lines := strings.Count(strings.TrimRight(in.Function, "\n"), "\n") + 1
	seen := map[string]bool{}
	var out []Suggestion
	for _, r := range raw {
		id, ok := known[strings.ToLower(strings.TrimSpace(r.Category))]
		s := Suggestion{
			Category: id, Line: r.Line,
			Title:          clean(r.Title, maxTitleRunes),
			Risk:           clean(r.Risk, maxTextRunes),
			Recommendation: clean(r.Recommendation, maxTextRunes),
		}
		if !ok || s.Line < 1 || s.Line > lines || s.Title == "" || s.Risk == "" || s.Recommendation == "" {
			continue
		}
		key := fmt.Sprintf("%s|%d|%s", s.Category, s.Line, strings.ToLower(s.Title))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
		if len(out) == MaxSuggestions {
			break
		}
	}
	return out, nil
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
