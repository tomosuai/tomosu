// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// The "Rejected findings → your rules" queue and contributing a rejected finding from
// the command line: the same draft and the same sending as
// the console, shown in full before anything is sent.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/safepath"
	"github.com/tomosuai/tomosu/engine/ui"
)

type contribFlags struct {
	signoff, target, credit, engine, token, repo, rules, reason string
	yes                                                         bool
}

func runContrib(args []string, out, errw io.Writer) error {
	if len(args) > 0 && (args[0] == "list" || args[0] == "correct" || args[0] == "propose" || args[0] == "apply") {
		return runContribAction(args[0], args[1:], out)
	}
	if len(args) == 0 || args[0] != "queue" {
		return usageError{"usage: contrib queue [--engine URL] [--json] | contrib list | contrib correct <finding-id> | contrib propose <pattern> | contrib apply <plan-id>"}
	}
	fs := flag.NewFlagSet("contrib queue", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	engine := fs.String("engine", "", "running engine to ask (e.g. http://localhost:7600)")
	asJSON := fs.Bool("json", false, "print as JSON")
	if _, err := parseAnywhere(fs, args[1:]); err != nil {
		return err
	}
	var q []ui.QueueItem
	if *engine != "" {
		var resp struct {
			Queue []ui.QueueItem `json:"queue"`
		}
		if err := newEngineClient(*engine, "").get("/api/contributions/queue", &resp); err != nil {
			return err
		}
		q = resp.Queue
	} else {
		q = localQueue(ef)
	}
	if *asJSON {
		return writeJSONOut(out, map[string]any{"queue": q})
	}
	if len(q) == 0 {
		fmt.Fprintln(out, "Nothing ready to contribute. Reject a finding as a false positive or with a wrong fix and it appears here.")
		return nil
	}
	fmt.Fprintf(out, "%d rejected finding(s) ready to contribute:\n", len(q))
	for _, it := range q {
		where := it.CheckID
		if it.File != "" {
			where += fmt.Sprintf(" · %s:%d", it.File, it.Line)
		}
		fmt.Fprintf(out, "  %s  %-20s %s  (%s)\n", it.At.Format("2006-01-02"), it.FindingID, where, it.Reason)
	}
	hint := ""
	if *engine != "" {
		hint = " --engine " + *engine
	}
	fmt.Fprintf(out, "Review one with: %s rules contribute finding:<id>%s --signoff \"Name <email>\"\n", brand.BinaryName, hint)
	return nil
}

// localQueue is the queue from this machine's own `fix reject` decisions.
func localQueue(ef engineFlags) []ui.QueueItem {
	var items []book.Item
	for _, r := range localReactions(ef) {
		r := r
		it := book.Item{Reaction: &r}
		it.ID, it.CheckID = r.FindingID, r.CheckID
		items = append(items, it)
	}
	var done []ui.Contribution
	for _, c := range loadContribs(ef.dir()) {
		done = append(done, c.Contribution)
	}
	return ui.BuildQueue(items, done)
}

func contributeFinding(out, errw io.Writer, ef engineFlags, cfgFlag, id string, path []string, o contribFlags) error {
	cfg, _ := loadConfig(cfgFlag, false, io.Discard)
	if cfg == nil {
		wd, _ := os.Getwd()
		cfg = config.Default(wd)
	}
	target := firstNonEmpty(o.target, cfg.Contrib.Repo, "bundle")
	var d *ui.ContributionDraft
	if o.engine != "" {
		var resp struct {
			Draft *ui.ContributionDraft `json:"draft"`
		}
		if err := newEngineClient(o.engine, o.token).get("/api/contributions/draft?from="+url.QueryEscape("finding:"+id), &resp); err != nil {
			return err
		}
		d = resp.Draft
		if o.target != "" {
			d.Target = o.target
		}
	} else {
		root := "."
		if len(path) == 1 {
			root = path[0]
		}
		ls, err := scanLocal(root, o.repo, o.rules, ef, errw, true)
		if err != nil {
			return err
		}
		f := ls.find(id)
		if f == nil {
			return notFound(id, root)
		}
		reason := o.reason
		if r, ok := localReactions(ef)[id]; ok && reason == "" && r.Reaction == graph.ReactionRejected {
			reason = r.Reason
		}
		src, _ := safepath.ReadFile(ls.root, f.Location.File)
		d = findingDraft(*f, reason, codeLines(src, f.Location.StartLine), target)
	}
	d.SignOff, d.Credit = o.signoff, o.credit
	fmt.Fprintf(out, "Contribution: %s (%s)\nTo: %s\n\n%s\n\nFiles:\n", d.Title, d.Kind, d.Target, d.Body)
	names := make([]string, 0, len(d.Files))
	for n := range d.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(out, "--- %s\n%s\n", n, d.Files[n])
	}
	if !o.yes {
		fmt.Fprintln(out, "Nothing was sent. Neutralise the example (in the console's review page, or by sending the edited files yourself), then run again with --yes and --signoff.")
		return nil
	}
	if !signOffRe.MatchString(d.SignOff) {
		return usageError{"--signoff \"Name <email>\" is required to send (Developer Certificate of Origin)"}
	}
	if o.engine != "" {
		form := url.Values{"source": {d.Source}, "kind": {d.Kind}, "title": {d.Title}, "body": {d.Body}, "target": {d.Target},
			"signoff": {d.SignOff}, "credit": {d.Credit}, "dco": {"1"}}
		for n, c := range d.Files {
			form.Set("file."+n, c)
		}
		var c ui.Contribution
		if err := newEngineClient(o.engine, o.token).post("/api/contributions", form, &c); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: %s %s\n", c.ID, c.Status, firstNonEmpty(c.URL, c.Target))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rec, err := submitContribution(ctx, ef.dir(), cfg, *d, "cli")
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	fmt.Fprintf(out, "%s: %s %s\n", rec.ID, rec.Status, firstNonEmpty(rec.URL, rec.Target))
	return nil
}
