// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

// Batched drafts: the customer's own model fixes several functions in one
// request. Each function appears once, with every problem found in it, and
// the model answers with one corrected function per block. Findings in the
// same function are therefore fixed together instead of the same code being
// sent once per finding.
//
// The same rules as a one-function draft apply: credential-looking values are
// hidden behind placeholders and restored locally, a request has no field for
// a check's detection logic, and every answer is untrusted. A block that is
// missing, repeated, unknown or still holds a placeholder is dropped on its
// own and never affects the other functions in the request.

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Problem is one reliability problem found in a function. Every field is
// public text from the rules matrix, never detection logic.
type Problem struct {
	Category     string // for example "21 Error-Handling Semantics"
	CategoryNote string // what the category prevents
	CheckName    string
	Risk         string
	Guidance     string
	BehaviorNote string
}

// DraftFunction is one function in a draft request.
type DraftFunction struct {
	// ID identifies the function in the request and in the answer. IDs must
	// be unique within a request.
	ID       int
	Language string
	Imports  string // the file's import lines
	Function string // the function to fix, verbatim
	// Excerpt is set when Function is only part of a function too large to
	// send whole, and says which part (for example "lines 1420-1460 of a
	// larger function"). The answer then replaces exactly those lines.
	Excerpt  string
	Problems []Problem
	// Previous and Feedback are set for a repair: the earlier draft and why
	// it was rejected by verification.
	Previous string
	Feedback string
}

// DraftBatchInput is everything one draft request may carry.
type DraftBatchInput struct {
	Functions []DraftFunction
	// Verdicts asks for a verdict line on every problem before the code
	// (see DraftBatchVerdicts).
	Verdicts bool
}

const (
	// draftBlockOverhead is the estimated size of a function block's own
	// header lines.
	draftBlockOverhead = 60
	// draftProblemOverhead is the same for each problem listed under it.
	draftProblemOverhead = 20
)

// DraftOverhead estimates, in tokens, what every draft request carries
// before any function: the instructions.
func DraftOverhead() int {
	system, _ := DraftBatchPrompt(DraftBatchInput{}, &Redactor{})
	return EstimateTokens(system)
}

// DraftFunctionCost estimates, in tokens, what one function adds to a draft
// request. The function counts twice, because the reply repeats it.
func DraftFunctionCost(f DraftFunction) int {
	n := 2*EstimateTokens(f.Function) + EstimateTokens(f.Imports) + draftBlockOverhead + EstimateTokens(f.Excerpt)
	for _, p := range f.Problems {
		n += EstimateTokens(p.Category+p.CategoryNote+p.CheckName+p.Risk+p.Guidance+p.BehaviorNote) + draftProblemOverhead
	}
	n += EstimateTokens(f.Previous) + EstimateTokens(f.Feedback)
	return n
}

// DraftBatchPrompt builds the instruction and the user message, hiding
// credential-looking literals with r so the caller can restore them in the
// answer. Placeholder numbers are unique across the whole request.
func DraftBatchPrompt(in DraftBatchInput, r *Redactor) (system, user string) {
	system = "You fix reliability problems in several numbered functions. Each function is independent: fix only the problems listed for it, and judge it on its own. " +
		"For each function, in the order given, reply with a line exactly like `=== FUNCTION 3 ===` (using that function's number) followed by the complete corrected function in one fenced code block. " +
		"Reply with nothing else. " + draftRules + " " + untrustedNote
	if in.Verdicts {
		system += " Before the code block of each function, judge every listed problem on its own line, exactly like `VERDICT 1: confirmed` or `VERDICT 2: doubtful: <one-sentence reason>` " +
			"(confirmed: the problem is real in this code; doubtful: it probably is not, for example it is handled elsewhere). Still return the function, unchanged if every problem is doubtful."
	}
	var b strings.Builder
	for _, f := range in.Functions {
		fmt.Fprintf(&b, "=== FUNCTION %d ===\n", f.ID)
		fmt.Fprintf(&b, "Language: %s\n", f.Language)
		b.WriteString("Problems to fix in this function:\n")
		for i, p := range f.Problems {
			fmt.Fprintf(&b, "%d. %s\n", i+1, p.CheckName)
			if p.Category != "" {
				if p.CategoryNote != "" {
					fmt.Fprintf(&b, "   Category: %s: %s\n", p.Category, p.CategoryNote)
				} else {
					fmt.Fprintf(&b, "   Category: %s\n", p.Category)
				}
			}
			if p.Risk != "" {
				fmt.Fprintf(&b, "   Why it matters: %s\n", p.Risk)
			}
			if p.Guidance != "" {
				fmt.Fprintf(&b, "   How to fix it: %s\n", p.Guidance)
			}
			if p.BehaviorNote != "" {
				fmt.Fprintf(&b, "   Expected behavior change: %s\n", p.BehaviorNote)
			}
		}
		if strings.TrimSpace(f.Imports) != "" {
			fmt.Fprintf(&b, "\nThe file's imports:\n```\n%s\n```\n", r.Redact(f.Imports))
		}
		if f.Excerpt != "" {
			fmt.Fprintf(&b, "\nThe code to fix is %s; the rest of the function is unchanged and not shown. "+
				"Return only this part, corrected, as one complete block that replaces exactly these lines: keep it self-contained, "+
				"with every bracket it opens closed inside it, and do not repeat or invent code from outside it.\n```\n%s\n```\n", f.Excerpt, r.Redact(f.Function))
		} else {
			fmt.Fprintf(&b, "\nThe function to fix:\n```\n%s\n```\n", r.Redact(f.Function))
		}
		if f.Feedback != "" {
			if f.Previous != "" {
				fmt.Fprintf(&b, "\nYour previous answer for this function:\n```\n%s\n```\n", r.Redact(f.Previous))
			}
			fmt.Fprintf(&b, "It was rejected by automatic verification: %s\nReturn a corrected version that passes.\n", f.Feedback)
		}
		b.WriteString("\n")
	}
	return withOverride("draftbatch", system), strings.TrimRight(b.String(), "\n") + "\n"
}

// DraftBatch asks the configured provider to fix several functions in one
// request. It returns the corrected code of each function whose block in the
// answer was usable, by function ID; functions without a usable block are
// simply absent. An error means the request itself failed.
func DraftBatch(ctx context.Context, cfg Config, in DraftBatchInput, client *http.Client) (map[int]string, error) {
	if len(in.Functions) == 0 {
		return nil, nil
	}
	r := &Redactor{}
	system, user := DraftBatchPrompt(in, r)
	est := 0
	ids := make([]int, 0, len(in.Functions))
	for _, f := range in.Functions {
		est += EstimateTokens(f.Function) + 40
		ids = append(ids, f.ID)
	}
	cfg.MaxOutputTokens = outputBudget(est)
	reply, err := complete(ctx, cfg, client, system, user)
	if err != nil {
		return nil, err
	}
	// The model saw placeholders where the code held secrets. Put the real
	// values back, and drop an answer that still has a placeholder: writing
	// it would replace a real value in the customer's file.
	return restoreDrafts(ParseDrafts(reply, ids), r), nil
}

var functionMarker = regexp.MustCompile(`(?m)^[ \t]*=== FUNCTION (\d+) ===[ \t]*$`)

// ParseDrafts splits a model reply into the code block of each function. Only
// the function numbers in ids are accepted; a repeated block is ignored (the
// first wins), as is a block without code. When the request held a single
// function and the reply has no marker, its first code block is used.
func ParseDrafts(reply string, ids []int) map[int]string {
	want := map[int]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := map[int]string{}
	marks := functionMarker.FindAllStringSubmatchIndex(reply, -1)
	if len(marks) == 0 {
		if len(ids) == 1 {
			if code, err := ExtractCode(reply); err == nil {
				out[ids[0]] = code
			}
		}
		return out
	}
	for i, m := range marks {
		id, err := strconv.Atoi(reply[m[2]:m[3]])
		if err != nil || !want[id] {
			continue
		}
		if _, dup := out[id]; dup {
			continue
		}
		end := len(reply)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		if code, err := ExtractCode(reply[m[1]:end]); err == nil && strings.TrimSpace(code) != "" {
			out[id] = code
		}
	}
	return out
}
