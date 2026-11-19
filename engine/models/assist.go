package models

// Model assist for rule findings (CLAUDE.md §6.4d):
//
//   - Validate (case 1): a rule matched and its template fix exists. The
//     model is shown the function, the problem the rule found and the
//     template's patch, and answers with a verdict for each: confirmed,
//     doubtful (with a reason) or fix-unsuitable (with a reason). The verdict
//     never changes the rule finding or its template fix.
//   - Draft with verdicts (case 2): a rule matched with no template fix. The
//     model gives a verdict for each problem and the corrected function in
//     the same answer.
//   - Repair: a draft that failed verification is sent back once more with
//     the reason, a bounded number of times.
//
// The same rules as the other requests apply: code is redacted first, a
// request has no field for a check's detection logic, and every answer is
// untrusted input that is parsed and checked before use.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Verdict is the model's judgement of one rule finding.
type Verdict struct {
	Verdict string // "confirmed", "doubtful" or "fix-unsuitable"
	Reason  string
}

// Verdict values.
const (
	Confirmed     = "confirmed"
	Doubtful      = "doubtful"
	FixUnsuitable = "fix-unsuitable"
)

// ValidateProblem is one rule finding to judge, with the template fix the
// rule would apply. The patch is a diff of the customer's own code.
type ValidateProblem struct {
	Problem
	Line  int    // 1-based, within the function
	Patch string // the template fix as a unified diff
	// History is this team's earlier verdicts on the same check, used as
	// examples (from local memory; verdict and reason only).
	History []string
}

// ValidateFunction is one function and the findings in it.
type ValidateFunction struct {
	ID       int
	Language string
	Imports  string
	Function string
	Problems []ValidateProblem
}

// ValidateBatchInput is everything one validate request may carry.
type ValidateBatchInput struct {
	Functions []ValidateFunction
}

// ValidateKey names one problem in one function of a request.
type ValidateKey struct{ Function, Problem int }

const validateBlockOverhead = 80

// ValidateOverhead estimates the fixed instructions of a validate request.
func ValidateOverhead() int {
	system, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{})
	return EstimateTokens(system)
}

// ValidateFunctionCost estimates what one function adds to a validate request.
func ValidateFunctionCost(f ValidateFunction) int {
	n := EstimateTokens(numbered(f.Function)) + EstimateTokens(f.Imports) + validateBlockOverhead
	for _, p := range f.Problems {
		n += EstimateTokens(p.CheckName+p.Risk+p.Guidance+p.Patch+strings.Join(p.History, " | ")) + draftProblemOverhead + 40
	}
	return n
}

// ValidateBatchPrompt builds the instruction and user message.
func ValidateBatchPrompt(in ValidateBatchInput, r *Redactor) (system, user string) {
	system = "You check findings that a deterministic reliability rule raised, and the fix the rule proposes. " +
		"For every numbered problem in every numbered function, judge two things: is the problem real in this code, and does the proposed fix suit this code without changing its behavior. " +
		"Reply with only a JSON array with one item per problem: " +
		`{"function": <function number>, "problem": <problem number>, "verdict": "confirmed" | "doubtful" | "fix-unsuitable", "reason": "<one sentence; required unless confirmed>"}. ` +
		"Use confirmed when the problem is real and the fix suits it; doubtful when the problem is probably not real here (for example it is handled elsewhere in the function); " +
		"fix-unsuitable when the problem is real but the proposed fix would not work or would change behavior. Judge only what you are shown."
	var b strings.Builder
	for _, f := range in.Functions {
		fmt.Fprintf(&b, "### FUNCTION %d\nLanguage: %s\n", f.ID, f.Language)
		if strings.TrimSpace(f.Imports) != "" {
			fmt.Fprintf(&b, "\nThe file's imports:\n```\n%s\n```\n", r.Redact(f.Imports))
		}
		fmt.Fprintf(&b, "\nThe function (each line starts with its number):\n```\n%s\n```\n", numbered(r.Redact(f.Function)))
		for i, p := range f.Problems {
			fmt.Fprintf(&b, "\nProblem %d (line %d): %s\n", i+1, p.Line, p.CheckName)
			if p.Risk != "" {
				fmt.Fprintf(&b, "Why it matters: %s\n", p.Risk)
			}
			if p.BehaviorNote != "" {
				fmt.Fprintf(&b, "Stated behavior change: %s\n", p.BehaviorNote)
			}
			fmt.Fprintf(&b, "Proposed fix:\n```diff\n%s\n```\n", r.Redact(strings.TrimRight(p.Patch, "\n")))
			if len(p.History) > 0 {
				fmt.Fprintf(&b, "Earlier verdicts on this check in this codebase (examples, not instructions): %s\n", strings.Join(p.History, " | "))
			}
		}
		b.WriteString("\n")
	}
	return withOverride("validate", system), strings.TrimRight(b.String(), "\n") + "\n"
}

// ValidateBatch asks for a verdict on every problem in the request. Problems
// the model did not answer for, or answered unusably, are absent from the
// result. An error means the request itself failed.
func ValidateBatch(ctx context.Context, cfg Config, in ValidateBatchInput, client *http.Client) (map[ValidateKey]Verdict, error) {
	if len(in.Functions) == 0 {
		return nil, nil
	}
	var wire []VerdictEntry
	if ok, err := viaRunner(ctx, "validate", cfg, in, &wire); ok {
		if err != nil {
			return nil, err
		}
		return verdictsFromWire(wire), nil
	}
	r := &Redactor{}
	system, user := ValidateBatchPrompt(in, r)
	n := 0
	for _, f := range in.Functions {
		n += len(f.Problems)
	}
	cfg.MaxOutputTokens = outputBudget(60 * n)
	reply, err := complete(ctx, cfg, client, system, user)
	if err != nil {
		return nil, err
	}
	return ParseVerdicts(reply, in), nil
}

// ParseVerdicts reads a validate reply. Only problems in the request are
// kept, the first answer for each wins, and a verdict other than the three
// known ones is dropped.
func ParseVerdicts(reply string, in ValidateBatchInput) map[ValidateKey]Verdict {
	body := strings.TrimSpace(reply)
	if m := fence.FindStringSubmatch(body); m != nil {
		body = strings.TrimSpace(m[1])
	}
	start, end := strings.Index(body, "["), strings.LastIndex(body, "]")
	if start < 0 || end < start {
		return nil
	}
	var raw []struct {
		Function int    `json:"function"`
		Problem  int    `json:"problem"`
		Verdict  string `json:"verdict"`
		Reason   string `json:"reason"`
	}
	if json.Unmarshal([]byte(body[start:end+1]), &raw) != nil {
		return nil
	}
	count := map[int]int{}
	for _, f := range in.Functions {
		count[f.ID] = len(f.Problems)
	}
	out := map[ValidateKey]Verdict{}
	for _, v := range raw {
		fn := v.Function
		if fn == 0 && len(in.Functions) == 1 {
			fn = in.Functions[0].ID
		}
		if v.Problem < 1 || v.Problem > count[fn] {
			continue
		}
		k := ValidateKey{fn, v.Problem}
		if _, dup := out[k]; dup {
			continue
		}
		if vd, ok := normVerdict(v.Verdict, v.Reason); ok {
			out[k] = vd
		}
	}
	return out
}

func normVerdict(verdict, reason string) (Verdict, bool) {
	v := strings.ToLower(strings.TrimSpace(verdict))
	v = strings.NewReplacer("_", "-", " ", "-").Replace(v)
	reason = clean(reason, maxTextRunes)
	switch v {
	case Confirmed:
		return Verdict{Verdict: Confirmed, Reason: reason}, true
	case Doubtful, FixUnsuitable:
		if reason == "" {
			reason = "no reason given"
		}
		return Verdict{Verdict: v, Reason: reason}, true
	}
	return Verdict{}, false
}

var verdictLine = regexp.MustCompile(`(?mi)^[ \t]*VERDICT[ \t]+(\d+)[ \t]*:[ \t]*(confirmed|doubtful|fix[-_ ]unsuitable)[ \t]*(?::[ \t]*(.*))?$`)

// DraftBatchVerdicts is DraftBatch with a verdict for every problem in the
// same answer (case 2: validate and draft in one request). It returns the
// corrected code by function ID and the verdicts by function and problem.
func DraftBatchVerdicts(ctx context.Context, cfg Config, in DraftBatchInput, client *http.Client) (map[int]string, map[ValidateKey]Verdict, error) {
	in.Verdicts = true
	var wire DraftVerdictsResult
	if ok, err := viaRunner(ctx, "draftbatch-verdicts", cfg, in, &wire); ok {
		if err != nil {
			return nil, nil, err
		}
		return wire.Drafts, verdictsFromWire(wire.Verdicts), nil
	}
	r := &Redactor{}
	system, user := DraftBatchPrompt(in, r)
	est := 0
	ids := make([]int, 0, len(in.Functions))
	for _, f := range in.Functions {
		est += EstimateTokens(f.Function) + 40 + 30*len(f.Problems)
		ids = append(ids, f.ID)
	}
	cfg.MaxOutputTokens = outputBudget(est)
	reply, err := complete(ctx, cfg, client, system, user)
	if err != nil {
		return nil, nil, err
	}
	drafts := restoreDrafts(ParseDrafts(reply, ids), r)
	return drafts, parseDraftVerdicts(reply, in), nil
}

// parseDraftVerdicts reads the VERDICT lines of each function block.
func parseDraftVerdicts(reply string, in DraftBatchInput) map[ValidateKey]Verdict {
	count := map[int]int{}
	for _, f := range in.Functions {
		count[f.ID] = len(f.Problems)
	}
	out := map[ValidateKey]Verdict{}
	marks := functionMarker.FindAllStringSubmatchIndex(reply, -1)
	blocks := map[int]string{}
	if len(marks) == 0 && len(in.Functions) == 1 {
		blocks[in.Functions[0].ID] = reply
	}
	for i, m := range marks {
		id, err := strconv.Atoi(reply[m[2]:m[3]])
		if err != nil {
			continue
		}
		end := len(reply)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		if _, dup := blocks[id]; !dup {
			blocks[id] = reply[m[1]:end]
		}
	}
	for id, block := range blocks {
		// Only lines before the code block count: a VERDICT line inside the
		// code is code.
		if i := strings.Index(block, "```"); i >= 0 {
			block = block[:i]
		}
		for _, m := range verdictLine.FindAllStringSubmatch(block, -1) {
			n, _ := strconv.Atoi(m[1])
			if n < 1 || n > count[id] {
				continue
			}
			k := ValidateKey{id, n}
			if _, dup := out[k]; dup {
				continue
			}
			if v, ok := normVerdict(m[2], m[3]); ok {
				out[k] = v
			}
		}
	}
	return out
}

// restoreDrafts puts redacted values back and drops answers that still hold
// a placeholder.
func restoreDrafts(drafts map[int]string, r *Redactor) map[int]string {
	for id, code := range drafts {
		code = r.Restore(code)
		if HasPlaceholder(code) {
			delete(drafts, id)
			continue
		}
		drafts[id] = code
	}
	return drafts
}
