// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

// The CI/CD gate: before a fix pull request is opened, Tomosu cloud decides in
// one request whether the changes are safe and ready to merge. Pro only.
//
// The prompt is not in this program. The engine sends the changes (and the
// person's own CI/CD prompt, when they wrote one) to Tomosu cloud, which holds
// the master prompt, makes the one model call and sends back a verdict. What this file
// does is shape and redact what is sent, and check what comes back.
//
// What is sent, only to Tomosu cloud and only when the person turned the gate
// on: for each change its finding's name and severity, the file's path and
// language, and the diff of the fix, redacted like every prompt; plus the
// person's own CI/CD prompt when they wrote one. Never other code, runtime
// evidence or a rule's detection logic.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudlink"
)

// GateThreshold is the ready score, out of 100, a batch needs to pass.
const GateThreshold = 70

// GateMaxTokens is the most one gate request may carry (an estimate). A larger
// batch is not split into several requests: it could not be judged as one
// whole, so it counts as not checked.
const GateMaxTokens = 24000

// maxCriteriaRunes is the longest custom prompt a request carries; config
// keeps it to the same length.
const maxCriteriaRunes = 4000

var (
	// ErrGateTooLarge says the changes do not fit one request.
	ErrGateTooLarge = errors.New("the changes are too large to check in one request")
	// ErrNotPro says the CI/CD check is for Pro accounts.
	ErrNotPro = errors.New("the CI/CD check is a Pro feature: this Tomosu account is not on a Pro plan")
	// errGateReply says Tomosu cloud's answer was not a verdict.
	errGateReply = errors.New("Tomosu cloud's answer is not the verdict the CI/CD check needs")
)

// GateChange is one fix that would go into the pull request.
type GateChange struct {
	ID       string // the finding's id, given back on each issue
	Title    string
	Severity string
	File     string
	Language string
	Diff     string // unified diff of the fix
}

// GateInput is everything one gate request needs.
type GateInput struct {
	// Custom is the person's own CI/CD prompt, or "" for Tomosu's own review.
	Custom  string
	Changes []GateChange
}

// GateIssue is one problem found in a change.
type GateIssue struct {
	ID             string // finding id of the change
	File           string
	Line           int
	Severity       string // critical, high, medium or low
	Category       string // security, behaviour, scope, correctness or criteria
	Problem        string
	Recommendation string
}

// GateFix is a corrected version of a change that had issues: a unified diff
// against the same file as the original change.
type GateFix struct {
	ID   string // finding id of the change it replaces
	File string
	Diff string
}

// GateVerdict is the decision on the whole batch.
type GateVerdict struct {
	Ready   bool
	Score   int // 0-100
	Summary string
	Issues  []GateIssue
	Fixes   []GateFix
}

// maxGateFixRunes is the most a corrected diff may be.
const maxGateFixRunes = 16000

// Passes reports whether the batch may go ahead: the verdict says it is ready
// and its score reaches the threshold.
func (v GateVerdict) Passes() bool { return v.Ready && v.Score >= GateThreshold }

// gateChangeBody and gateBody are the request to Tomosu cloud.
type gateChangeBody struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	File     string `json:"file"`
	Language string `json:"language,omitempty"`
	Diff     string `json:"diff"`
}

type gateBody struct {
	Custom  string           `json:"custom,omitempty"`
	Changes []gateChangeBody `json:"changes"`
}

// gateRequest builds what is sent: everything redacted, the person's prompt
// cleaned and capped. The same input gives the same request.
func gateRequest(in GateInput) (gateBody, *Redactor) {
	r := &Redactor{}
	b := gateBody{Custom: r.Redact(cleanCriteria(in.Custom))}
	for _, c := range in.Changes {
		b.Changes = append(b.Changes, gateChangeBody{ID: c.ID, Title: clean(r.Redact(c.Title), maxTitleRunes), Severity: strings.TrimSpace(c.Severity),
			File: clean(c.File, 300), Language: clean(c.Language, 40), Diff: r.Redact(strings.TrimRight(c.Diff, "\n"))})
	}
	return b, r
}

// cleanCriteria trims the person's prompt, keeps its line breaks, and drops
// control characters and what goes past the limit.
func cleanCriteria(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\t' || r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if rs := []rune(out); len(rs) > maxCriteriaRunes {
		out = string(rs[:maxCriteriaRunes])
	}
	return out
}

// CIGate asks Tomosu cloud, in one request, whether the changes are ready to
// merge. The request always goes to Tomosu cloud, whatever provider the person
// chose for model assist, because the gate is a Tomosu feature; Tomosu cloud
// decides which model runs it (a normal OpenAI call), not the engine. An error
// means the batch could not be checked.
func CIGate(ctx context.Context, cfg Config, in GateInput, client *http.Client) (GateVerdict, error) {
	if len(in.Changes) == 0 {
		return GateVerdict{Ready: true, Score: 100, Summary: "There were no changes to check."}, nil
	}
	body, redactor := gateRequest(in)
	size := EstimateTokens(body.Custom)
	for _, c := range body.Changes {
		size += EstimateTokens(c.Diff) + EstimateTokens(c.Title) + EstimateTokens(c.File)
	}
	if size > GateMaxTokens {
		return GateVerdict{}, ErrGateTooLarge
	}
	base, token, err := tomosuEndpoint()
	if err != nil {
		return GateVerdict{}, err
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if client == nil {
		client = &http.Client{}
	}
	var out gateReply
	hc, err := tomosuHTTP(client, base, cloudlink.CIGate)
	if err != nil {
		return GateVerdict{}, err
	}
	if err := post(ctx, hc, base+"/ci-gate", map[string]string{"Authorization": "Bearer " + token}, body, &out); err != nil {
		return GateVerdict{}, gateError(err)
	}
	return out.verdict(in.Changes, redactor)
}

// gateError turns the cloud's status into what a person can act on.
func gateError(err error) error {
	switch msg := err.Error(); {
	case strings.Contains(msg, " 402"):
		return errors.New("the free model credit of your Tomosu account is used up or its free period has ended; the CI/CD check cannot run until it renews")
	case strings.Contains(msg, " 401"):
		return ErrNoTomosuAccount
	case strings.Contains(msg, " 403"):
		return ErrNotPro
	case strings.Contains(msg, " 413"):
		return ErrGateTooLarge
	}
	return err
}

// gateReply is Tomosu cloud's verdict. Fields are pointers so that a reply
// with no score is told apart from a score of zero.
type gateReply struct {
	Ready   *bool    `json:"ready"`
	Score   *float64 `json:"ready_score"`
	Summary string   `json:"summary"`
	Issues  []struct {
		ID             string `json:"id"`
		File           string `json:"file"`
		Line           int    `json:"line"`
		Severity       string `json:"severity"`
		Category       string `json:"category"`
		Problem        string `json:"problem"`
		Recommendation string `json:"recommendation"`
	} `json:"issues"`
	// Fixes is read on its own, so that corrected diffs in an unexpected shape
	// cost only the diffs and never the verdict and its recommendations.
	Fixes json.RawMessage `json:"fixes"`
}

// gateFixReply is one corrected diff in the reply.
type gateFixReply struct {
	ID   string `json:"id"`
	File string `json:"file"`
	Diff string `json:"diff"`
}

// verdict checks the reply. A reply with no ready flag or no score is an error:
// a gate must not guess. Issues about a change that is not in the batch are
// dropped, and the text is cleaned and capped.
func (g gateReply) verdict(changes []GateChange, r *Redactor) (GateVerdict, error) {
	if g.Ready == nil || g.Score == nil {
		return GateVerdict{}, fmt.Errorf("%w: ready and ready_score are required", errGateReply)
	}
	known := map[string]string{}
	for _, c := range changes {
		known[c.ID] = c.File
	}
	v := GateVerdict{Ready: *g.Ready, Score: clampScore(*g.Score), Summary: clean(g.Summary, maxTextRunes)}
	for _, it := range g.Issues {
		file, ok := known[it.ID]
		problem := clean(it.Problem, maxTextRunes)
		if !ok || problem == "" {
			continue
		}
		if f := clean(it.File, 300); f != "" {
			file = f
		}
		v.Issues = append(v.Issues, GateIssue{ID: it.ID, File: file, Line: max(it.Line, 0), Severity: gateSeverity(it.Severity),
			Category: gateCategory(it.Category), Problem: problem, Recommendation: clean(it.Recommendation, maxTextRunes)})
	}
	// A corrected diff replaces a change that had an issue. The model saw
	// redacted code, so it may repeat a placeholder: the originals go back
	// in, and a diff that still has one is dropped, because applying it would
	// write a placeholder over a real value.
	withIssue := map[string]bool{}
	for _, i := range v.Issues {
		withIssue[i.ID] = true
	}
	var fixes []gateFixReply
	_ = json.Unmarshal(g.Fixes, &fixes) // malformed: no corrected diffs, the verdict stands
	seen := map[string]bool{}
	for _, f := range fixes {
		file, ok := known[f.ID]
		diff := strings.TrimSpace(strings.ReplaceAll(f.Diff, "\r\n", "\n"))
		if !ok || !withIssue[f.ID] || seen[f.ID] || diff == "" || len([]rune(diff)) > maxGateFixRunes {
			continue
		}
		if r != nil {
			diff = r.Restore(diff)
		}
		if HasPlaceholder(diff) || !looksLikeDiff(diff) {
			continue
		}
		seen[f.ID] = true
		if x := clean(f.File, 300); x != "" {
			file = x
		}
		v.Fixes = append(v.Fixes, GateFix{ID: f.ID, File: file, Diff: diff + "\n"})
	}
	return v, nil
}

// looksLikeDiff reports a unified diff: a hunk header and a changed line.
func looksLikeDiff(d string) bool {
	hunk, changed := false, false
	for _, l := range strings.Split(d, "\n") {
		switch {
		case strings.HasPrefix(l, "@@ "):
			hunk = true
		case (strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++")) || (strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---")):
			changed = true
		}
	}
	return hunk && changed
}

func clampScore(f float64) int {
	switch {
	case f < 0:
		return 0
	case f > 100:
		return 100
	}
	return int(f + 0.5)
}

func gateSeverity(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "critical", "high", "medium", "low":
		return s
	}
	return "medium"
}

func gateCategory(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "security", "behaviour", "scope", "correctness", "criteria":
		return s
	}
	return "behaviour"
}
