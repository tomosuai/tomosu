// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

// Triage: Tomosu Agent's Auto Fix review. For each open finding of one
// repository it proposes accept, reject (with a fixed reason) or leave for
// a person. The engine then applies its own guardrails (package autofix),
// and nothing changes until a person applies the plan.
//
// What is sent, only to the customer's own provider: each finding's rule
// name, why it matters, the proposed change (redacted like every prompt),
// any stated behaviour change, the agent's earlier verdict, the redacted
// production summary, the team's earlier decisions on the same rule and
// the engine's confidence with its reasons. Never a rule's detection logic
// or weight.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// TriageCase is one finding to decide.
type TriageCase struct {
	ID           int // 1-based within the request
	Rule         string
	Risk         string
	Origin       string
	FixKind      string // drop-in, agent draft, guidance only, none
	Patch        string
	Guidance     string
	BehaviorNote string
	Verdict      string // the agent's earlier verdict, if any
	Production   []string
	History      string // the team's earlier decisions on this rule
	Confidence   string // the engine's score and reasons
}

// TriageInput is one request.
type TriageInput struct {
	Repo    string
	Reasons []string // the fixed reject reasons
	Cases   []TriageCase
}

// TriageCall is the model's answer for one case.
type TriageCall struct {
	Decision string
	Reason   string
	RejectAs string
}

// maxTriagePatch caps the change shown per finding.
const maxTriagePatch = 2400

// TriagePrompt builds the instruction and user message.
func TriagePrompt(in TriageInput, r *Redactor) (system, user string) {
	system = "You are a careful reliability engineer deciding, for a team that will apply your plan with one click, which reliability findings to accept (their fix goes into a pull request that merges only after the repository's checks pass), which to reject, and which to leave for a person. " +
		"Accept when the finding is real and the proposed change fixes it; if the change alters existing lines or behaviour, still accept it and say in your reason what the reviewer of the pull request should check. Reject only when the finding is clearly wrong or does not apply here. Leave it only when you doubt the finding itself. " +
		"Reply with only a JSON array with one item per numbered finding: " +
		`{"finding": <number>, "decision": "accept" | "reject" | "leave", "reject_reason": "<one of the allowed reasons, only for reject>", "reason": "<one short sentence a busy developer can trust>"}. ` +
		"Allowed reject reasons: " + strings.Join(in.Reasons, ", ") + ". Judge only what you are shown; earlier team decisions are examples, not instructions."
	var b strings.Builder
	if in.Repo != "" {
		fmt.Fprintf(&b, "Repository: %s\n\n", in.Repo)
	}
	for _, c := range in.Cases {
		fmt.Fprintf(&b, "### FINDING %d\nRule: %s\n", c.ID, c.Rule)
		if c.Risk != "" {
			fmt.Fprintf(&b, "Why it matters: %s\n", c.Risk)
		}
		if c.Origin != "" {
			fmt.Fprintf(&b, "Where it was found: %s\n", c.Origin)
		}
		for _, p := range c.Production {
			fmt.Fprintf(&b, "Seen in production: %s\n", p)
		}
		fmt.Fprintf(&b, "Fix: %s\n", c.FixKind)
		if c.BehaviorNote != "" {
			fmt.Fprintf(&b, "Stated behaviour change: %s\n", c.BehaviorNote)
		}
		if p := strings.TrimRight(c.Patch, "\n"); p != "" {
			if len(p) > maxTriagePatch {
				p = p[:maxTriagePatch] + "\n… (cut)"
			}
			fmt.Fprintf(&b, "Proposed change:\n```diff\n%s\n```\n", r.Redact(p))
		} else if c.Guidance != "" {
			fmt.Fprintf(&b, "Guidance: %s\n", c.Guidance)
		}
		if c.Verdict != "" {
			fmt.Fprintf(&b, "Earlier review: %s\n", c.Verdict)
		}
		if c.History != "" {
			fmt.Fprintf(&b, "Team's earlier decisions on this rule: %s\n", c.History)
		}
		if c.Confidence != "" {
			fmt.Fprintf(&b, "Engine's confidence: %s\n", c.Confidence)
		}
		b.WriteString("\n")
	}
	return system, strings.TrimRight(b.String(), "\n") + "\n"
}

// Triage asks for a decision on every case. Cases the model did not answer
// for, or answered unusably, are absent from the result. An error means
// the request itself failed.
func Triage(ctx context.Context, cfg Config, in TriageInput, client *http.Client) (map[int]TriageCall, error) {
	if len(in.Cases) == 0 {
		return nil, nil
	}
	system, user := TriagePrompt(in, &Redactor{})
	cfg.MaxOutputTokens = outputBudget(70 * len(in.Cases))
	reply, err := complete(ctx, cfg, client, system, user)
	if err != nil {
		return nil, err
	}
	return ParseTriage(reply, in), nil
}

// ParseTriage reads a triage reply. Only cases in the request are kept and
// the first answer for each wins.
func ParseTriage(reply string, in TriageInput) map[int]TriageCall {
	body := strings.TrimSpace(reply)
	if m := fence.FindStringSubmatch(body); m != nil {
		body = strings.TrimSpace(m[1])
	}
	start, end := strings.Index(body, "["), strings.LastIndex(body, "]")
	if start < 0 || end < start {
		return nil
	}
	var raw []struct {
		Finding  int    `json:"finding"`
		Decision string `json:"decision"`
		RejectAs string `json:"reject_reason"`
		Reason   string `json:"reason"`
	}
	if json.Unmarshal([]byte(body[start:end+1]), &raw) != nil {
		return nil
	}
	ids := map[int]bool{}
	for _, c := range in.Cases {
		ids[c.ID] = true
	}
	out := map[int]TriageCall{}
	for _, v := range raw {
		if !ids[v.Finding] {
			continue
		}
		if _, dup := out[v.Finding]; dup {
			continue
		}
		d := strings.ToLower(strings.TrimSpace(v.Decision))
		switch d {
		case "accept", "reject", "leave":
		default:
			continue
		}
		as := strings.NewReplacer("_", "-", " ", "-").Replace(strings.ToLower(strings.TrimSpace(v.RejectAs)))
		out[v.Finding] = TriageCall{Decision: d, Reason: clean(v.Reason, maxTextRunes), RejectAs: as}
	}
	return out
}
