// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book

// What the Pro CI/CD check said about a finding's fix, and the corrected fix
// it wrote, kept per finding so the finding's page shows them and the person
// can choose the corrected fix. They are kept in the state database (like the
// agent's answers) and expire, because the code moves on.

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/state"
)

// reviewDoc is the state database document the reviews are kept in.
const reviewDoc = "gate/reviews"

// reviewKeep is how long a review is kept: a corrected fix is a diff against
// the code as it was, and that code changes.
const reviewKeep = 30 * 24 * time.Hour

func (b *Book) reviewDB() *state.DB {
	if b.cfg.DataDir == "" {
		return nil
	}
	db, err := state.Open(b.cfg.DataDir)
	if err != nil {
		return nil
	}
	return db
}

// loadReviews reads the saved reviews once, dropping old ones (called with
// b.revMu held).
func (b *Book) loadReviews() {
	if b.revLoaded {
		return
	}
	b.revLoaded = true
	b.revs = map[string]finding.GateReview{}
	if db := b.reviewDB(); db != nil {
		if js, ok, err := db.GetDoc(reviewDoc); err == nil && ok {
			_ = json.Unmarshal(js, &b.revs)
		}
	}
	now := b.cfg.Now()
	for id, r := range b.revs {
		if now.Sub(r.At) > reviewKeep {
			delete(b.revs, id)
		}
	}
}

// saveReviews writes the reviews (called with b.revMu held). A failure only
// means they are not there after a restart.
func (b *Book) saveReviews() {
	if db := b.reviewDB(); db != nil {
		if js, err := json.Marshal(b.revs); err == nil {
			_ = db.PutDoc(reviewDoc, js)
		}
	}
}

// reviewsCopy is the reviews for one listing.
func (b *Book) reviewsCopy() map[string]finding.GateReview {
	b.revMu.Lock()
	defer b.revMu.Unlock()
	b.loadReviews()
	out := make(map[string]finding.GateReview, len(b.revs))
	for k, v := range b.revs {
		out[k] = v
	}
	return out
}

// SetReview keeps the CI/CD check's answer about a finding. A corrected fix
// the person already chose stays chosen only if it is the same patch.
func (b *Book) SetReview(id string, r finding.GateReview) {
	b.revMu.Lock()
	defer b.revMu.Unlock()
	b.loadReviews()
	if old, ok := b.revs[id]; ok && old.Chosen && old.CorrectedPatch == r.CorrectedPatch && r.CorrectedPatch != "" {
		r.Chosen = true
	}
	r.At = b.cfg.Now()
	b.revs[id] = r
	b.saveReviews()
	b.dropJoined()
}

// UseCorrected makes the corrected fix the finding's fix. It reports false
// when the finding has no corrected fix.
func (b *Book) UseCorrected(id string) bool {
	return b.choose(id, true)
}

// UseOriginal goes back to the fix the rule or the agent made.
func (b *Book) UseOriginal(id string) bool {
	return b.choose(id, false)
}

func (b *Book) choose(id string, chosen bool) bool {
	b.revMu.Lock()
	defer b.revMu.Unlock()
	b.loadReviews()
	r, ok := b.revs[id]
	if !ok || strings.TrimSpace(r.CorrectedPatch) == "" {
		return false
	}
	r.Chosen = chosen
	b.revs[id] = r
	b.saveReviews()
	b.dropJoined()
	return true
}

// ClearReviews forgets the reviews of findings that passed the check. A
// corrected fix the person chose is kept: it is the fix of the pull request.
func (b *Book) ClearReviews(ids ...string) {
	b.revMu.Lock()
	defer b.revMu.Unlock()
	b.loadReviews()
	changed := false
	for _, id := range ids {
		if r, ok := b.revs[id]; ok && !r.Chosen {
			delete(b.revs, id)
			changed = true
		}
	}
	if changed {
		b.saveReviews()
		b.dropJoined()
	}
}

// forgetReview drops a finding's review (it was rejected).
func (b *Book) forgetReview(id string) {
	b.revMu.Lock()
	defer b.revMu.Unlock()
	b.loadReviews()
	if _, ok := b.revs[id]; ok {
		delete(b.revs, id)
		b.saveReviews()
		b.dropJoined()
	}
}

// dropJoined makes the next listing rebuild, so a change shows at once.
func (b *Book) dropJoined() {
	b.joinMu.Lock()
	b.joinedOK = false
	b.joinMu.Unlock()
}

// withReview puts a finding's review on it and, when the person chose the
// corrected fix, makes that its fix.
func withReview(f finding.Finding, revs map[string]finding.GateReview) finding.Finding {
	r, ok := revs[f.ID]
	if !ok {
		return f
	}
	f.Review = &r
	if r.Chosen && strings.TrimSpace(r.CorrectedPatch) != "" {
		f.Fix = correctedFix(f.Fix, r)
	}
	return f
}

// correctedFix is the fix the CI/CD check wrote, as an AI-drafted one: it
// keeps the original's written guidance and applies like any drafted fix.
func correctedFix(prev *finding.Fix, r finding.GateReview) *finding.Fix {
	fx := &finding.Fix{Kind: finding.FixAIDraft, Patch: r.CorrectedPatch, Safety: r.CorrectedSafety}
	if prev != nil {
		fx.Guidance, fx.Before, fx.BehaviorNote = prev.Guidance, prev.Before, prev.BehaviorNote
	}
	note := "Corrected after the CI/CD check; review the change."
	fx.BehaviorNote = strings.TrimSpace(fx.BehaviorNote + " " + note)
	return fx
}
