// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Agent memory and audit reports for the console, and the `audit` and
// `memory stats` commands.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/audit"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/premerge"
)

// memoryView is the Agent memory page's view of agentmem.
type memoryView struct{ mem *agentmem.Memory }

func (m memoryView) Stats() agentmem.Stats {
	es, _ := m.mem.Load()
	return agentmem.Summarize(m.mem, es, time.Now())
}

func (m memoryView) Entries(kind string, n int) []agentmem.Entry {
	es, _ := m.mem.Load()
	out := []agentmem.Entry{}
	for i := len(es) - 1; i >= 0 && len(out) < n; i-- {
		if kind == "" || es[i].Kind == kind {
			out = append(out, es[i])
		}
	}
	return out
}

func (m memoryView) Reset() error { return m.mem.Reset() }

// auditView builds audit reports from the running engine.
type auditView struct {
	code  *codestore.Store
	recs  *book.Book
	evlog *events.Store
	prs   *fixpr.Store
}

func (a auditView) Report(since, until time.Time) audit.Report {
	in := audit.Input{Since: since, Until: until}
	if a.code != nil {
		for _, e := range a.code.Latest() {
			in.Code = append(in.Code, audit.Code{Repo: e.Repo, Commit: e.Commit, Services: e.Services, Loaded: e.Loaded, Index: e.Index})
		}
	}
	if a.recs != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		items, _ := a.recs.List(ctx, book.Filter{View: "open"})
		cancel()
		for _, it := range items {
			in.Findings = append(in.Findings, it.Finding)
		}
	}
	if a.evlog != nil {
		in.Events, _ = a.evlog.Query(events.Filter{Since: since, Until: until})
	}
	if a.prs != nil {
		in.PRs, _ = a.prs.List()
	}
	return audit.Build(in)
}

// audit [--since 30d] [--format text|json|csv] [--table repos|files|...]
// [--engine URL | path]
func runAudit(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	since := fs.String("since", "30d", "period: 7d, 30d, 12h, 2w or a date (YYYY-MM-DD)")
	format := fs.String("format", "text", "text, json or csv")
	table := fs.String("table", "repos", "for csv: repos, files, scans, agents or activity")
	engine := fs.String("engine", "", "running engine to report on (e.g. http://localhost:7600)")
	rulesFlag := fs.String("rules", "", "rules directory or signed bundle (for a path)")
	repo := fs.String("repo", "", "repository name to record (for a path)")
	outFile := fs.String("out", "", "write to this file instead of the terminal")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usageError{"usage: audit [--since 30d] [--format text|json|csv] [--table repos|files|scans|agents|activity] [--engine URL | path]"}
	}
	w := out
	if *outFile != "" {
		f, err := os.Create(*outFile)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	if *engine != "" {
		q := url.Values{"since": {*since}, "format": {*format}, "table": {*table}}
		resp, err := newEngineClient(*engine, "").raw("/api/audit?" + q.Encode())
		if err != nil {
			return err
		}
		_, err = w.Write(resp)
		return err
	}
	now := time.Now()
	from, err := audit.ParseSince(*since, now)
	if err != nil {
		return usageError{err.Error()}
	}
	in := audit.Input{Since: from, Until: now}
	if st, err := events.Open(ef.dir(), 0); err == nil {
		in.Events, _ = st.Query(events.Filter{Since: from, Until: now})
		st.Close()
	}
	in.PRs, _ = fixpr.OpenStore(ef.dir()).List()
	if len(pos) == 1 {
		// Check the folder now: files, functions and findings.
		ls, err := scanLocal(pos[0], *repo, *rulesFlag, ef, errw, false)
		if err != nil {
			return err
		}
		gitRepo, commit := premerge.GitInfo(pos[0])
		name := firstNonEmpty(*repo, ls.idx.Repo, gitRepo, pos[0])
		in.Code = []audit.Code{{Repo: name, Commit: firstNonEmpty(ls.idx.Commit, commit), Loaded: now, Index: ls.idx}}
		rejected := localReactions(ef)
		for _, f := range ls.findings {
			if r, ok := rejected[f.ID]; ok && r.Reaction == "rejected" {
				continue
			}
			f.Location.Repo = name
			in.Findings = append(in.Findings, f)
		}
	}
	rep := audit.Build(in)
	switch *format {
	case "json":
		return rep.JSON(w)
	case "csv":
		return rep.CSV(w, *table)
	case "text":
		rep.Text(w)
		if len(pos) == 0 && len(rep.Repos) == 0 {
			fmt.Fprintf(w, "\n(Nothing checked yet here. Give a folder, `%s audit .`, or a running engine, `--engine http://localhost:7600`.)\n", brand.BinaryName)
		}
		return nil
	}
	return usageError{"--format must be text, json or csv"}
}

// memory stats
func memoryStats(mem *agentmem.Memory, asJSON bool, out io.Writer) error {
	es, err := mem.Load()
	if err != nil {
		return err
	}
	st := agentmem.Summarize(mem, es, time.Now())
	if asJSON {
		return writeJSONOut(out, map[string]any{"stats": st, "explained": agentmem.Explained})
	}
	fmt.Fprintf(out, "Agent memory: %s (%d entries, %d bytes, kept %d days; never leaves this machine)\n", st.Path, st.Entries, st.SizeBytes, st.Days)
	if st.Oldest != nil {
		fmt.Fprintf(out, "From %s to %s\n", st.Oldest.Local().Format("2006-01-02 15:04"), st.Newest.Local().Format("2006-01-02 15:04"))
	}
	fmt.Fprintln(out, "\nWhat it stores, and why:")
	for _, e := range agentmem.Explained {
		fmt.Fprintf(out, "  %-10s %d  %s\n             Why: %s\n", e.Kind, st.ByKind[e.Kind], e.What, e.Why)
	}
	print := func(title string, m map[string]int) {
		if len(m) == 0 {
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintf(out, "\n%s:", title)
		for _, k := range keys {
			fmt.Fprintf(out, " %s %d ·", k, m[k])
		}
		fmt.Fprintln(out)
	}
	print("Verdicts", st.Verdicts)
	print("Fixes drafted by source", st.FixSources)
	fmt.Fprintf(out, "\nDrafts verified: %d · suggested patterns: %d (%d in shadow) · runs: %d, %d requests, ~%d tokens\n",
		st.DraftsOK, st.Suggestions.Patterns, st.Suggestions.Shadow, st.Runs, st.Requests, st.Tokens)
	if len(st.TopChecks) > 0 {
		fmt.Fprintln(out, "\nChecks remembered most:")
		for _, c := range st.TopChecks {
			fmt.Fprintf(out, "  %4d  %s\n", c.Count, c.Name)
		}
	}
	return nil
}
