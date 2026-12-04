// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/outcome"
)

// runFixTimeline is `fix timeline [<finding-id>]`: where each accepted fix
// is on its way to production (fix safety, phase 1). With --engine it asks
// the running engine, which also knows the running services; without, it
// reads this data folder (and --index-dir, when given).
func runFixTimeline(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("fix timeline", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	engine := fs.String("engine", "", "running engine to ask (e.g. http://localhost:7600)")
	token := fs.String("token", "", "the engine's UI token")
	indexDir := fs.String("index-dir", "", "code indexes to look for the fixes in (without --engine)")
	asJSON := fs.Bool("json", false, "print as JSON")
	rest, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	id := ""
	if len(rest) > 0 {
		id = rest[0]
	}
	var ts []outcome.Timeline
	if *engine != "" {
		c := newEngineClient(*engine, *token)
		if id != "" {
			var resp struct {
				Timeline outcome.Timeline `json:"timeline"`
			}
			if err := c.get("/api/fixes/"+url.PathEscape(id)+"/timeline", &resp); err != nil {
				return err
			}
			ts = []outcome.Timeline{resp.Timeline}
		} else {
			var resp struct {
				Timelines []outcome.Timeline `json:"timelines"`
			}
			if err := c.get("/api/fixes/timelines", &resp); err != nil {
				return err
			}
			ts = resp.Timelines
		}
	} else {
		src := outcome.Sources{PRs: fixpr.OpenStore(ef.dir()).List}
		if *indexDir != "" {
			cs := codestore.Open(*indexDir, nil)
			if err := cs.Reload(); err != nil {
				fmt.Fprintf(errw, "warning: %v\n", err)
			}
			src.Indexes = func() []outcome.Index { return indexesForOutcomes(cs.All()) }
		}
		t := outcome.Open(ef.dir(), src)
		if id != "" {
			tl := t.Get(id)
			if tl == nil {
				return codeError{code: exitScanError, msg: "no fix pull request was opened for " + id}
			}
			ts = []outcome.Timeline{*tl}
		} else {
			ts = t.All()
		}
	}
	if *asJSON {
		if ts == nil {
			ts = []outcome.Timeline{}
		}
		return writeJSONOut(out, map[string]any{"timelines": ts, "counts": outcome.Count(ts), "paid_steps": "locked"})
	}
	if len(ts) == 0 {
		fmt.Fprintln(out, "No fix pull requests yet. Accept a fix to open one.")
		return nil
	}
	for _, t := range ts {
		pr := t.Repo
		if t.Number > 0 {
			pr = fmt.Sprintf("%s#%d", t.Repo, t.Number)
		}
		fmt.Fprintf(out, "%s  %s  %s\n", t.FindingID, t.CheckID, pr)
		line := func(name string, done bool, at string) {
			mark := "  "
			if done {
				mark = "✓ "
			}
			fmt.Fprintf(out, "  %s%-38s %s\n", mark, name, at)
		}
		line("pull request opened", true, opt(&t.OpenedAt))
		fmt.Fprintf(out, "  🔒 %-38s %s\n", "checks followed and repaired", "unlock to get this feature")
		if t.Stage == outcome.StageClosed {
			fmt.Fprintf(out, "  ✗ %-38s\n", "closed without merging")
			fmt.Fprintln(out)
			continue
		}
		line("merged", t.MergedAt != nil, opt(t.MergedAt))
		line("in the code "+shortSHA(t.PresentCommit), t.PresentAt != nil, opt(t.PresentAt))
		if t.RevertedAt != nil {
			fmt.Fprintf(out, "  ✗ %-38s %s\n", "reverted "+shortSHA(t.RevertedCommit), opt(t.RevertedAt))
		} else {
			line("deployed", t.DeployedAt != nil, opt(t.DeployedAt))
			fmt.Fprintf(out, "  🔒 %-38s %s\n", "production checked after the deploy", "unlock to get this feature")
			line("kept 14 days", t.KeptAt != nil, opt(t.KeptAt))
		}
		if t.Note != "" {
			fmt.Fprintf(out, "  %s\n", t.Note)
		}
		fmt.Fprintln(out)
	}
	return nil
}

func opt(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

func shortSHA(c string) string {
	if len(c) > 10 {
		return c[:10]
	}
	return c
}
