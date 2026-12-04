// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"strings"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/pri"
	"github.com/tomosuai/tomosu/engine/ui"
)

// scanCleanup is what removing a branch or repository from the app clears
// besides its scans. Any field may be nil; that part is then skipped.
type scanCleanup struct {
	reactions *graph.Store
	mem       *agentmem.Memory
	prs       *fixpr.Store
	pri       *cloudclient.Link
	// recs lists what the app still shows once the scans are gone (the
	// running engine's own findings and other branches), so nothing they
	// share with the removed scans is cleared.
	recs *book.Book
}

// RemoveScans removes a branch (or, with branch "", every branch of the
// repository) from the app: its kept scans, then the decisions, Tomosu Agent
// memory and fix pull request records of findings that no longer appear
// anywhere, and the repository's PRI history once nothing of it is left. The
// removal itself is recorded in the audit log.
func (b branchScanner) RemoveScans(ctx context.Context, repo, branch, host, by string) (ui.ScanRemoval, error) {
	var res ui.ScanRemoval
	gone, err := b.store.RemoveAll(repo, branch, host)
	if err != nil {
		return res, err
	}
	res.Scans = len(gone)
	ids := map[string]bool{}
	for _, sc := range gone {
		repo = sc.Repo // the stored spelling
		for _, f := range sc.Findings {
			ids[f.ID] = true
		}
	}
	// Keep whatever is still shown: a finding of the running engine or of
	// another branch with the same id keeps its decision and memory.
	repoLeft := false
	for _, sc := range b.store.List() {
		if strings.EqualFold(sc.Repo, repo) {
			repoLeft = true
		}
	}
	for _, f := range b.store.Findings() {
		delete(ids, f.ID)
	}
	c := b.cleanup
	if c.recs != nil {
		items, err := c.recs.List(ctx, book.Filter{View: "all-with-rejected"})
		if err != nil {
			return res, err
		}
		for _, it := range items {
			delete(ids, it.ID)
			if strings.EqualFold(it.Location.Repo, repo) {
				repoLeft = true
			}
		}
	}
	if c.reactions != nil {
		if res.Decisions, err = c.reactions.DeleteReactions(ids); err != nil {
			return res, err
		}
	}
	if c.mem != nil {
		forRepo := ""
		if !repoLeft {
			forRepo = repo
		}
		if res.Memory, err = c.mem.Forget(ids, forRepo); err != nil {
			return res, err
		}
	}
	if c.prs != nil {
		recs, err := c.prs.Forget(ids)
		if err != nil {
			return res, err
		}
		for _, r := range recs {
			if r.State == fixpr.StateOpen && r.URL != "" {
				res.OpenPulls = append(res.OpenPulls, r.URL)
			}
		}
	}
	if c.pri != nil && !repoLeft {
		if err := c.pri.Forget(pri.KindRepo, repo); err != nil {
			return res, err
		}
		res.PRI = true
	}
	if b.evlog != nil {
		what := "branch " + branch
		if branch == "" {
			what = "every branch"
		}
		_ = b.evlog.Add(events.Event{Kind: events.KindSetting, Source: "ui", Actor: by, Repo: repo, Label: "removed from the app:",
			Detail: what, Count: res.Scans})
	}
	if b.changed != nil {
		b.changed()
	}
	return res, nil
}
