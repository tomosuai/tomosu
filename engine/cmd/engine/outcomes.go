// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/outcome"
)

// newFixTracker follows each accepted fix from its pull request to
// production (fix safety). It reads only
// what the engine already has: the fix pull request records, the finding's
// file, the code indexes (with the fix markers CI records in them) and the
// services production reports. Nothing leaves this engine.
func newFixTracker(dataDir string, prs *fixpr.Store, recs *book.Book, code *codestore.Store, view *runtimeView) *outcome.Tracker {
	src := outcome.Sources{PRs: prs.List}
	if recs != nil {
		src.File = func(id string) string {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			it, err := recs.Get(ctx, id)
			if err != nil || it == nil {
				return ""
			}
			return it.Location.File
		}
	}
	if code != nil {
		src.Indexes = func() []outcome.Index { return indexesForOutcomes(code.All()) }
	}
	if view != nil {
		src.Running = func() []outcome.Running {
			svcs, err := view.Services()
			if err != nil {
				return nil
			}
			var out []outcome.Running
			for _, s := range svcs {
				if s.Code.Repo != "" && s.Code.Commit != "" {
					out = append(out, outcome.Running{Service: s.ServiceKeyString(), Repo: s.Code.Repo, Commit: s.Code.Commit})
				}
			}
			return out
		}
	}
	return outcome.Open(dataDir, src)
}

// indexesForOutcomes keeps from each index only the fix markers per file.
func indexesForOutcomes(es []*codestore.Entry) []outcome.Index {
	out := make([]outcome.Index, 0, len(es))
	for _, e := range es {
		if e == nil || e.Index == nil {
			continue
		}
		ix := outcome.Index{Repo: e.Repo, Commit: e.Commit, At: e.ModTime, Markers: map[string][]string{}}
		for _, f := range e.Index.Files {
			if len(f.FixMarkers) > 0 {
				ix.Markers[f.Path] = f.FixMarkers
			}
		}
		out = append(out, ix)
	}
	return out
}

// watchFixes works the timelines out now and then, so first-seen times
// (deployed, reverted) are recorded even when nobody opens the console.
func watchFixes(ctx context.Context, t *outcome.Tracker, every time.Duration) {
	tk := time.NewTicker(every)
	defer tk.Stop()
	for {
		t.All()
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}
