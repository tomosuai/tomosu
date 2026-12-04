// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package book keeps the running engine's list of recommendations: pre-merge
// findings on the code it has indexes for, joined with the runtime signals
// that fire in production, minus anything people
// rejected.
//
// Pre-merge checks run on the latest index of each repository whenever that
// index or the rules change. Drop-in fixes need the source; the engine never
// needs repository credentials, so fixes are written only for repositories
// given a source folder (--source repo=dir). Without one, findings carry the
// written guidance and the developer gets the change from their own checkout
// (`fix accept`).
package book

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/correlate"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/investigate"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/state"
)

// Rules supplies the current rules.
type Rules interface {
	Current() ([]*rules.Check, string)
}

// Config wires a Book.
type Config struct {
	Code  *codestore.Store
	Rules Rules
	Eval  *rules.Evaluator
	// Runtime returns runtime findings by status ("active", "resolved", "").
	Runtime func(status string) ([]finding.Finding, error)
	Store   *graph.Store
	// Sources maps a repository (as recorded in its index) to a local folder
	// holding the same commit, so drop-in fixes can be written.
	Sources map[string]string
	Now     func() time.Time
	// Assist, when set, runs model assist on one
	// repository's findings after the rules produced them. It runs in the
	// background: the list shows the rules' findings until it finishes and
	// never waits for it, and its result is dropped if the index or rules
	// changed meanwhile.
	Assist func(ctx context.Context, e *codestore.Entry, root string, fs []finding.Finding) []finding.Finding
	// Investigate, when set, runs model assist on one runtime finding no
	// rule finding explains: root holds the code at
	// e's commit. It runs in the background, one at a time; the finding is
	// shown as the rules left it until it returns, and is replaced by what it
	// returns (nothing replaces it when it returns none).
	Investigate func(ctx context.Context, e *codestore.Entry, root string, r finding.Finding) []finding.Finding
	// DataDir, when set, is the engine's data folder: Investigate's answers
	// are kept in its state database, so a restart does not spend the model
	// budget on the same signals again. An agent/runtime-causes.json from an
	// older version is imported once.
	DataDir string
	// Draft, when set, drafts fixes for rule findings a runtime signal was
	// routed to that have no drop-in fix at runtime, with the production
	// evidence. Like Investigate it runs in the
	// background and its answers replace the findings' fixes.
	Draft func(ctx context.Context, e *codestore.Entry, root string, fs []finding.Finding) []finding.Finding
	// AgentOff, when Investigate or Draft is not set, says why (shown on the
	// findings as why Tomosu Agent did not look).
	AgentOff string
	// ListCache, when positive, is how long the joined and investigated list
	// of findings is reused between calls. Building it walks every index and
	// every runtime signal, and a page asks for it several times (a service
	// page lists open, accepted and rejected findings), so without a cache
	// each click repeats seconds of work. Reactions are never cached: they
	// are read fresh on every call. Zero (the default) caches nothing.
	ListCache time.Duration
	// Branches, when set, returns findings from on-demand branch scans.
	// They are listed with the others but never joined with production
	// signals, which come from the deployed code.
	Branches func() []finding.Finding
	// OnReaction, when set, is told about every Accept and Reject (for the
	// operations log).
	OnReaction func(it *Item, r graph.Reaction)
	// AgentGate, when set, is Tomosu Agent's schedule and daily budget as
	// they are now (agentgate.go); it is asked on every pass, so a change in
	// Settings applies at once. Nil: the agent works continuously.
	AgentGate func() AgentGate
}

// Book is safe for concurrent use.
type Book struct {
	cfg   Config
	mu    sync.Mutex
	cache map[string]cached // by index path
	// assisting marks index paths with model assist in flight.
	assisting map[string]bool
	// agentRT holds model assist's answers for runtime findings, by
	// investigation key; agentBusy is set while one is being worked on.
	agentRT map[string]agentAnswer
	// inflight marks the investigation and draft keys being worked on.
	inflight map[string]bool
	// joined is the last joined and investigated list, for ListCache. Its
	// own mutex is held while building it, so calls that arrive meanwhile
	// wait for that build and reuse it instead of repeating the work.
	joinMu    sync.Mutex
	joinedAt  time.Time
	joined    []finding.Finding
	joinedErr error
	joinedOK  bool
	// revs are the CI/CD check's reviews by finding id (review.go).
	revMu     sync.Mutex
	revs      map[string]finding.GateReview
	revLoaded bool
	// win is an interval schedule's run window, askedFor the findings
	// someone asked the agent about, queued whether the last pass left work
	// waiting, and assistLater the indexes whose model assist waits for
	// the schedule (agentgate.go). All under mu.
	win         window
	askedFor    map[string]bool
	queued      bool
	assistLater map[string]bool
}

// agentAnswer is what model assist returned for one runtime finding.
type agentAnswer struct {
	At       time.Time         `json:"at"`
	Findings []finding.Finding `json:"findings,omitempty"`
}

// agentCacheDoc is the state database document the answers are kept in.
const agentCacheDoc = "agent/runtime-causes"

func (b *Book) agentDB() *state.DB {
	if b.cfg.DataDir == "" {
		return nil
	}
	db, err := state.Open(b.cfg.DataDir)
	if err != nil {
		return nil
	}
	return db
}

// loadAgentCache reads saved answers; a missing or unreadable store starts
// empty.
func loadAgentCache(dataDir string) map[string]agentAnswer {
	m := map[string]agentAnswer{}
	if dataDir == "" {
		return m
	}
	db, err := state.Open(dataDir)
	if err != nil {
		return m
	}
	_ = db.ImportDoc(agentCacheDoc, filepath.Join(dataDir, "agent", "runtime-causes.json"))
	if b, ok, err := db.GetDoc(agentCacheDoc); err == nil && ok {
		_ = json.Unmarshal(b, &m)
	}
	foldDraftKeys(m)
	return m
}

// saveAgentCache writes the answers (called with b.mu held). Failures only
// mean the next restart asks again.
func (b *Book) saveAgentCache() {
	db := b.agentDB()
	if db == nil {
		return
	}
	if js, err := json.Marshal(b.agentRT); err == nil {
		_ = db.PutDoc(agentCacheDoc, js)
	}
}

// agentRetry is how long an investigation that found nothing waits before it
// is tried again.
const agentRetry = time.Hour

type cached struct {
	mod      time.Time
	rules    string
	findings []finding.Finding
	stats    premerge.Stats
}

// New returns a Book.
func New(cfg Config) *Book {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Book{cfg: cfg, cache: map[string]cached{}, assisting: map[string]bool{}, agentRT: loadAgentCache(cfg.DataDir), inflight: map[string]bool{},
		askedFor: map[string]bool{}, assistLater: map[string]bool{}}
}

// Item is a recommendation with its latest reaction.
type Item struct {
	finding.Finding
	// Name is the check's display name.
	Name     string          `json:"name"`
	Reaction *graph.Reaction `json:"reaction,omitempty"`
}

// Filter selects items.
type Filter struct {
	// View is "open" (default: everything not rejected), "seen" (Pre-merge
	// + Runtime), "runtime", "pre-merge", "rejected", "accepted" or
	// "resolved" (runtime signals that stopped firing).
	View string
}

// Source returns the source folder configured for a repository, or "".
func (b *Book) Source(repo string) string { return b.cfg.Sources[repo] }

// Checks returns the current checks by id.
func (b *Book) Checks() map[string]*rules.Check {
	checks, _ := b.cfg.Rules.Current()
	m := make(map[string]*rules.Check, len(checks))
	for _, c := range checks {
		m[c.ID] = c
	}
	return m
}

// Code returns pre-merge findings on the latest index of each repository,
// re-evaluating indexes that changed.
func (b *Book) Code(ctx context.Context) ([]finding.Finding, error) {
	checks, version := b.cfg.Rules.Current()
	var out []finding.Finding
	var firstErr error
	for _, e := range b.cfg.Code.Latest() {
		b.mu.Lock()
		c, ok := b.cache[e.Path]
		b.mu.Unlock()
		if !ok || !c.mod.Equal(e.ModTime) || c.rules != version {
			src := b.cfg.Sources[e.Repo]
			res, err := premerge.Evaluate(ctx, b.cfg.Eval, checks, e.Index, premerge.Options{RulesVersion: version, SourceRoot: src, Now: b.cfg.Now})
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("pre-merge checks on %s: %w", e.Repo, err)
				}
				continue
			}
			c = cached{mod: e.ModTime, rules: version, findings: res.Findings, stats: res.Stats}
			b.mu.Lock()
			b.cache[e.Path] = c
			b.mu.Unlock()
			b.assist(e, src, c)
		} else {
			b.mu.Lock()
			later := b.assistLater[e.Path]
			b.mu.Unlock()
			if later {
				b.assist(e, b.cfg.Sources[e.Repo], c)
			}
		}
		out = append(out, c.findings...)
	}
	return out, firstErr
}

// assist starts model assist for one index's fresh findings, if configured
// and the repository has a source folder (drafts need the code).
func (b *Book) assist(e *codestore.Entry, root string, c cached) {
	if b.cfg.Assist == nil || root == "" || len(c.findings) == 0 {
		return
	}
	// The schedule decides when this runs too: an interval schedule runs
	// it in its window, on-signal and manual only for findings production
	// points at (not here), and nothing runs while the daily budget is used
	// up. It is kept for later rather than dropped.
	g := b.gate()
	b.mu.Lock()
	if g.BudgetOut || g.Mode == GateOnSignal || g.Mode == GateManual || (g.Mode == GateEvery && !b.win.Open) {
		b.assistLater[e.Path] = true
		b.mu.Unlock()
		return
	}
	delete(b.assistLater, e.Path)
	if b.assisting[e.Path] {
		b.mu.Unlock()
		return
	}
	b.assisting[e.Path] = true
	b.mu.Unlock()
	work := append([]finding.Finding(nil), c.findings...)
	go func() {
		out := b.cfg.Assist(context.Background(), e, root, work)
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.assisting, e.Path)
		if cur, ok := b.cache[e.Path]; ok && cur.mod.Equal(c.mod) && cur.rules == c.rules && out != nil {
			cur.findings = out
			b.cache[e.Path] = cur
		}
	}()
}

// categorized is implemented by rule sources that also supply categories.
type categorized interface {
	Categories() []rules.Category
}

// investigate traces each runtime finding to its likely cause in the code
// and routes it to the rule findings there.
func (b *Book) investigate(fs []finding.Finding, checks map[string]*rules.Check) []finding.Finding {
	cats := map[string]rules.Category{}
	if c, ok := b.cfg.Rules.(categorized); ok {
		for _, x := range c.Categories() {
			cats[x.ID] = x
		}
	}
	in := investigate.Input{Findings: fs, Checks: checks, Categories: cats}
	if b.cfg.Code != nil {
		in.Indexes = func(repo, commit string) (cur, prev *indexer.Index) {
			c, p := b.cfg.Code.Deployed(repo, commit)
			if c != nil {
				cur = c.Index
			}
			if p != nil {
				prev = p.Index
			}
			return cur, prev
		}
	}
	return b.agentPass(investigate.Run(in))
}

// agentPass hands the investigated findings to Tomosu Agent: it opens an
// interval schedule's window when a run is due, starts what the schedule
// allows, and closes the window once nothing is left waiting.
func (b *Book) agentPass(out []finding.Finding) []finding.Finding {
	g, now := b.gate(), b.cfg.Now()
	b.mu.Lock()
	b.openWindow(g, now)
	b.queued = false
	b.mu.Unlock()
	out = b.agentCauses(out)
	out = b.draftCauses(out)
	b.mu.Lock()
	b.closeWindow(g, now, b.queued)
	b.mu.Unlock()
	return out
}

// mergeAgentCauses folds causes model assist named for different signals in
// the same function and category into one finding carrying every signal's
// evidence, so one problem is listed once.
func mergeAgentCauses(fs []finding.Finding) []finding.Finding {
	type key struct{ repo, file, symbol, category string }
	at := map[key]int{}
	var out []finding.Finding
	for _, f := range fs {
		if f.Origin != finding.OriginRuntime || !f.AISuggested() || f.Investigation == nil {
			out = append(out, f)
			continue
		}
		k := key{f.Location.Repo, f.Location.File, f.Location.Symbol, f.Category}
		i, seen := at[k]
		if !seen {
			at[k] = len(out)
			out = append(out, f)
			continue
		}
		m := &out[i]
		for _, sig := range f.Investigation.Signals {
			if !contains(m.Investigation.Signals, sig) {
				inv := *m.Investigation
				inv.Signals = append(append([]string{}, inv.Signals...), sig)
				m.Investigation = &inv
				m.Evidence = append(append([]finding.Evidence{}, m.Evidence...), f.Evidence...)
				m.Reasoning.WhatMatched = append(append([]string{}, m.Reasoning.WhatMatched...), "also explains production signal "+sig)
			}
		}
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// agentKey identifies a runtime finding and the suspects model assist was
// shown, so new evidence asks again.
func agentKey(f finding.Finding) string {
	var b strings.Builder
	b.WriteString(f.ID)
	for _, s := range f.Investigation.Suspects {
		b.WriteString("|" + s.File + ":" + s.Symbol)
	}
	// A new kind of error is new evidence: ask again rather than reuse (or
	// wait out the retry time of) an answer given for other errors. Only the
	// error's type is part of the key, not its count, which changes always.
	for _, e := range f.Investigation.Errors {
		if i := strings.Index(e, ":"); i > 0 {
			e = e[:i]
		} else if i := strings.LastIndex(e, " ("); i > 0 {
			e = e[:i]
		}
		b.WriteString("|err:" + e)
	}
	return b.String()
}

// refreshEvidence keeps model assist's findings showing the signal's latest
// numbers.
func refreshEvidence(old, cur []finding.Evidence) []finding.Evidence {
	if len(cur) == 0 {
		return old
	}
	out := make([]finding.Evidence, 0, len(cur))
	for i, e := range cur {
		if i < len(old) {
			e.LinkDetail = old[i].LinkDetail
		}
		out = append(out, e)
	}
	return out
}

// Refresh evaluates changed indexes now (the engine calls it on a timer so
// pages stay fast).
func (b *Book) Refresh(ctx context.Context) error {
	_, err := b.Code(ctx)
	return err
}

// List returns recommendations, ranked.
func (b *Book) List(ctx context.Context, f Filter) ([]Item, error) {
	reacts, err := b.cfg.Store.LatestReactions()
	if err != nil {
		return nil, err
	}
	checks := b.Checks()
	if f.View == "resolved" {
		rt, err := b.cfg.Runtime("resolved")
		return wrap(rt, reacts, checks, b.categoryNames(), b.reviewsCopy(), nil), err
	}
	all, cerr, err := b.joinedList(ctx, checks)
	if err != nil {
		return nil, err
	}
	keep := func(it Item) bool {
		rejected := it.Reaction != nil && it.Reaction.Reaction == graph.ReactionRejected
		switch f.View {
		case "all-with-rejected":
			return true
		case "rejected":
			return rejected
		case "accepted":
			return it.Reaction != nil && it.Reaction.Reaction == graph.ReactionAccepted
		case "seen":
			return !rejected && it.Origin == finding.OriginBoth
		case "runtime":
			return !rejected && it.Origin == finding.OriginRuntime
		case "pre-merge":
			return !rejected && it.Origin == finding.OriginPreMerge
		}
		return !rejected
	}
	return wrap(all, reacts, checks, b.categoryNames(), b.reviewsCopy(), keep), cerr
}

// joinedList is every finding the console lists: the code's findings joined
// with the runtime signals, investigated, and the branch scans. With
// Config.ListCache set, a list built within that time is reused.
func (b *Book) joinedList(ctx context.Context, checks map[string]*rules.Check) ([]finding.Finding, error, error) {
	build := func() ([]finding.Finding, error, error) {
		code, cerr := b.Code(ctx)
		rt, err := b.cfg.Runtime("active")
		if err != nil {
			return nil, nil, err
		}
		rt = dropFallbacks(rt, checks)
		all := b.investigate(correlate.Join(code, rt, checks), checks)
		if b.cfg.Branches != nil {
			all = append(all, b.cfg.Branches()...)
		}
		return all, cerr, nil
	}
	if b.cfg.ListCache <= 0 {
		return build()
	}
	b.joinMu.Lock()
	defer b.joinMu.Unlock()
	if !b.joinedOK || time.Since(b.joinedAt) > b.cfg.ListCache {
		all, cerr, err := build()
		if err != nil {
			return nil, nil, err
		}
		b.joined, b.joinedErr, b.joinedAt, b.joinedOK = all, cerr, time.Now(), true
	}
	// A copy, so a caller sorting or extending it cannot change the cache.
	return append([]finding.Finding(nil), b.joined...), b.joinedErr, nil
}

// categoryNames maps category ids to names, when the rules know them.
func (b *Book) categoryNames() map[string]string {
	out := map[string]string{}
	if cr, ok := b.cfg.Rules.(interface{ Categories() []rules.Category }); ok {
		for _, c := range cr.Categories() {
			out[c.ID] = c.Name
		}
	}
	return out
}

// DisplayName is what a finding is called on every surface: its rule's
// name; for a finding Tomosu Agent found, the pattern it named, else its
// category's name; never a bare "ai.21".
func DisplayName(f finding.Finding, checks map[string]*rules.Check, cats map[string]string) string {
	if c := checks[f.CheckID]; c != nil && c.Name != "" {
		return c.Name
	}
	if t := strings.TrimSpace(f.Title); t != "" {
		return t
	}
	if f.AISuggested() {
		cat := f.Category
		if cat == "" {
			cat = strings.TrimPrefix(f.CheckID, finding.AICheckPrefix)
		}
		if n := cats[cat]; n != "" {
			return n + " (found by " + finding.Agent() + ")"
		}
		return "Found by " + finding.Agent()
	}
	return f.CheckID
}

func wrap(fs []finding.Finding, reacts map[string]graph.Reaction, checks map[string]*rules.Check, cats map[string]string, revs map[string]finding.GateReview, keep func(Item) bool) []Item {
	out := make([]Item, 0, len(fs))
	for _, f := range fs {
		f = withReview(f, revs)
		f.Severity = finding.SeverityOf(f)
		it := Item{Finding: f, Name: DisplayName(f, checks, cats)}
		if r, ok := reacts[f.ID]; ok {
			it.Reaction = &r
		}
		if keep == nil || keep(it) {
			out = append(out, it)
		}
	}
	return out
}

// Counts are the number of open items per view.
type Counts struct {
	Open, Seen, Runtime, PreMerge, Rejected, Accepted int
}

// Count tallies items for the views.
func (b *Book) Count(ctx context.Context) (Counts, error) {
	all, err := b.List(ctx, Filter{View: "all-with-rejected"})
	var c Counts
	for _, it := range all {
		switch {
		case it.Reaction != nil && it.Reaction.Reaction == graph.ReactionRejected:
			c.Rejected++
			continue
		case it.Reaction != nil && it.Reaction.Reaction == graph.ReactionAccepted:
			c.Accepted++
		}
		c.Open++
		switch it.Origin {
		case finding.OriginBoth:
			c.Seen++
		case finding.OriginRuntime:
			c.Runtime++
		default:
			c.PreMerge++
		}
	}
	return c, err
}

// Get returns one item, open or not.
func (b *Book) Get(ctx context.Context, id string) (*Item, error) {
	for _, view := range []string{"all-with-rejected", "resolved"} {
		items, err := b.List(ctx, Filter{View: view})
		if err != nil && items == nil {
			return nil, err
		}
		for i := range items {
			if items[i].ID == id {
				return &items[i], nil
			}
		}
	}
	return nil, nil
}

// React records an Accept or Reject on an item.
func (b *Book) React(ctx context.Context, id, reaction, reason, note, source string) (*Item, error) {
	it, err := b.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, fmt.Errorf("no finding %s", id)
	}
	r := graph.Reaction{FindingID: id, CheckID: it.CheckID, Reaction: reaction, Reason: reason, Note: note, Source: source, At: b.cfg.Now()}
	if err := b.cfg.Store.AddReaction(r); err != nil {
		return nil, err
	}
	if reaction == graph.ReactionRejected {
		b.forgetReview(id)
	}
	it.Reaction = &r
	if b.cfg.OnReaction != nil {
		b.cfg.OnReaction(it, r)
	}
	return it, nil
}
