// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

// Rule proposals: a pattern people accepted repeatedly as
// AI-suggested findings is turned into a candidate deterministic rule. The
// customer's own model writes a CEL condition from the index facts of the
// flagged code and of the fixed code; the engine then runs the rule against
// those examples and sends failures back, a bounded number of times. The
// result is the customer's own rule, starts in shadow, and is promoted only
// by a person.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ProposeInput is what a condition request carries: public pattern text and
// the facts the indexer recorded for the examples (from the customer's own
// code). It never carries any existing check's detection logic.
type ProposeInput struct {
	Category string
	Title    string
	Risk     string
	// Positive and Negative are site facts as JSON: sites the rule must
	// match, and sites (from the fixed code) it must not.
	Positive []string
	Negative []string
	// Feedback is why the previous condition failed its examples.
	Previous string
	Feedback string
}

// Proposal is the model's answer.
type Proposal struct {
	Target    string `json:"target"`
	Condition string `json:"condition"`
}

// ProposePrompt builds the request.
func ProposePrompt(in ProposeInput) (system, user string) {
	system = "You write detection rules for a deterministic code checker. A rule is a CEL expression over one indexed code site, available as `site` (its facts are the JSON fields shown), " +
		"and a target, the site kind it runs on (for example call, loop, except, function). The rule must be true for every positive site and false for every negative site. " +
		"Use only fields that appear in the facts shown, prefer simple, general conditions over matching exact strings of one example, and use has(site.x) before reading a field that may be absent. " +
		`Reply with only a JSON object: {"target": "<site kind>", "condition": "<CEL expression>"}.`
	var b strings.Builder
	fmt.Fprintf(&b, "Pattern: %s (category %s)\nWhy it matters: %s\n\n", in.Title, in.Category, in.Risk)
	for i, p := range in.Positive {
		fmt.Fprintf(&b, "Positive site %d (must match):\n%s\n\n", i+1, Redact(p))
	}
	for i, n := range in.Negative {
		fmt.Fprintf(&b, "Negative site %d (must not match):\n%s\n\n", i+1, Redact(n))
	}
	if in.Feedback != "" {
		fmt.Fprintf(&b, "Your previous rule:\n%s\nIt failed its examples: %s\nReturn a corrected rule.\n", in.Previous, in.Feedback)
	}
	return system, strings.TrimRight(b.String(), "\n") + "\n"
}

// ProposeRule asks the configured provider for a rule.
func ProposeRule(ctx context.Context, cfg Config, in ProposeInput, client *http.Client) (Proposal, error) {
	system, user := ProposePrompt(in)
	cfg.MaxOutputTokens = minOutputTokens
	reply, err := complete(ctx, cfg, client, system, user)
	if err != nil {
		return Proposal{}, err
	}
	body := strings.TrimSpace(reply)
	if m := fence.FindStringSubmatch(body); m != nil {
		body = strings.TrimSpace(m[1])
	}
	start, end := strings.Index(body, "{"), strings.LastIndex(body, "}")
	if start < 0 || end < start {
		return Proposal{}, errNoJSON
	}
	var p Proposal
	if err := json.Unmarshal([]byte(body[start:end+1]), &p); err != nil {
		return Proposal{}, fmt.Errorf("%w: %v", errNoJSON, err)
	}
	p.Target, p.Condition = strings.TrimSpace(p.Target), strings.TrimSpace(p.Condition)
	if p.Target == "" || p.Condition == "" {
		return Proposal{}, fmt.Errorf("%w: target and condition are required", errNoJSON)
	}
	return p, nil
}
