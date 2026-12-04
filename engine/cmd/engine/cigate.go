// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// The Pro CI/CD check before a fix pull request opens (settings ci_gate.*):
// the accepted changes go to Tomosu cloud's model in one request, and the
// pull request opens only when the answer is "ready" with a score of at
// least models.GateThreshold. Everything here runs before fixpr is called,
// so a blocked batch leaves no branch and no commit behind.

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/models"
)

// gateTimeout bounds the one model call.
const gateTimeout = 90 * time.Second

type ciGate struct {
	// settings reads the live settings, so turning the check on or off in
	// Settings takes effect at once.
	settings func() (config.CIGate, models.Config)
	// pro says this install is on a Pro plan (the cloud has the last word).
	pro func() bool
	// check makes the one model call. models.CIGate unless a test replaces it.
	check func(ctx context.Context, cfg models.Config, in models.GateInput) (models.GateVerdict, error)
}

// gateFiles reads the file a finding is in, as it is now, so a corrected fix
// can be tried on it before anything is opened. Nil: the fixes are shown but
// cannot be checked against the file.
type gateFiles func(ctx context.Context, it *book.Item) ([]byte, error)

func newCIGate(settings func() (config.CIGate, models.Config), pro func() bool) *ciGate {
	return &ciGate{settings: settings, pro: pro, check: func(ctx context.Context, cfg models.Config, in models.GateInput) (models.GateVerdict, error) {
		return models.CIGate(ctx, cfg, in, nil)
	}}
}

// review checks the changes the items would make. It returns nil when the
// pull request may open, and a *fixpr.GateBlocked when it may not: the
// changes were judged not ready, or they could not be checked (no sign-in,
// no credit, a timeout, an unreadable answer, too large). A check that cannot
// run never lets the pull request through. With the check off, or no Pro
// plan, it does nothing.
func (g *ciGate) review(ctx context.Context, items []*book.Item, files gateFiles) error {
	if g == nil || g.settings == nil {
		return nil
	}
	set, mc := g.settings()
	if !set.Enabled || (g.pro != nil && !g.pro()) {
		return nil
	}
	in := models.GateInput{}
	if set.Custom() {
		in.Custom = set.Prompt
	}
	for _, it := range items {
		if it == nil || it.Fix == nil || !it.Fix.HasChange() {
			continue
		}
		in.Changes = append(in.Changes, gateChange(it))
	}
	if len(in.Changes) == 0 {
		return nil
	}
	mc.Timeout = gateTimeout
	ctx, cancel := context.WithTimeout(ctx, gateTimeout+10*time.Second)
	defer cancel()
	v, err := g.check(ctx, mc, in)
	if err != nil {
		return &fixpr.GateBlocked{Reason: gateReason(err), Threshold: models.GateThreshold, Findings: len(in.Changes)}
	}
	if v.Passes() {
		return nil
	}
	b := &fixpr.GateBlocked{Checked: true, Score: v.Score, Threshold: models.GateThreshold, Summary: v.Summary, Findings: len(in.Changes), Repo: items[0].Location.Repo}
	for _, c := range in.Changes {
		b.IDs = append(b.IDs, c.ID)
	}
	for _, i := range v.Issues {
		b.Issues = append(b.Issues, fixpr.GateIssue{ID: i.ID, File: i.File, Line: i.Line, Severity: i.Severity,
			Category: i.Category, Problem: i.Problem, Recommendation: i.Recommendation})
	}
	byID := map[string]*book.Item{}
	for _, it := range items {
		if it != nil {
			byID[it.ID] = it
		}
	}
	for _, f := range v.Fixes {
		if gf, ok := g.verifyFix(ctx, byID[f.ID], f, files); ok {
			b.Fixes = append(b.Fixes, gf)
		}
	}
	return b
}

// verifyFix tries a corrected diff on the file as it is now. A diff that does
// not apply, does not parse or changes a function signature is dropped (false):
// the issue and its recommendation still show. One that passes is Checked. One
// that cannot be tried (no way to read the file, a language the engine does
// not index) is offered, labelled as not checked against the file.
func (g *ciGate) verifyFix(ctx context.Context, it *book.Item, f models.GateFix, files gateFiles) (fixpr.GateFix, bool) {
	out := fixpr.GateFix{ID: f.ID, File: f.File, Diff: f.Diff}
	if it == nil {
		return out, false
	}
	if files == nil {
		out.Note = "not checked against the file: it is read from your code host when the pull request opens"
		return out, true
	}
	src, err := files(ctx, it)
	if err != nil {
		out.Note = "not checked against the file: it could not be read now (" + err.Error() + ")"
		return out, true
	}
	newSrc, err := fixes.ApplyPatch(src, f.Diff)
	if err != nil {
		return out, false
	}
	lang, ok := indexer.ForExtension(filepath.Ext(it.Location.File))
	if !ok {
		out.Checked = true
		out.Note = "applies to the file; its syntax was not checked, as this language is not indexed"
		out.Safety = []string{"applies to the file as it is now"}
		return out, true
	}
	dc, err := fixes.CheckDraft(ctx, nil, nil, &indexer.File{Language: lang, Path: it.Location.File}, src, newSrc, nil)
	if err != nil {
		return out, false
	}
	out.Checked = true
	out.Safety = append([]string{"applies to the file as it is now", "corrected after the CI/CD check"}, dc.Safety...)
	return out, true
}

// gateChange is what the check is told about one fix: the finding's name and
// severity, the file, and the diff.
func gateChange(it *book.Item) models.GateChange {
	title := firstNonEmpty(it.Name, it.Title, it.CheckID)
	return models.GateChange{ID: it.ID, Title: title, Severity: it.Severity, File: it.Location.File,
		Language: strings.TrimPrefix(filepath.Ext(it.Location.File), "."), Diff: gateDiff(it.Fix)}
}

// gateDiff is the unified diff of a fix; a fix without one is shown as its
// before and after text.
func gateDiff(f *finding.Fix) string {
	if strings.TrimSpace(f.Patch) != "" {
		return f.Patch
	}
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(f.Before, "\n"), "\n") {
		b.WriteString("-" + l + "\n")
	}
	for _, l := range strings.Split(strings.TrimRight(f.After, "\n"), "\n") {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}

// gateReason says, in a sentence a person can act on, why the check could
// not run.
func gateReason(err error) string {
	switch {
	case errors.Is(err, models.ErrNoTomosuAccount):
		return "sign in to Tomosu cloud on the Profile page, then accept again."
	case errors.Is(err, models.ErrNotPro):
		return "the CI/CD check is a Pro feature; turn it off in Settings or upgrade the account."
	case errors.Is(err, models.ErrGateTooLarge):
		return "the changes are too large for one check; accept fewer findings at a time."
	case errors.Is(err, context.DeadlineExceeded):
		return "the check did not answer in time; try again."
	}
	return err.Error() + "."
}
