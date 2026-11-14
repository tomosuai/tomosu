// Package book keeps the running engine's list of recommendations: pre-merge
// findings on the code it has indexes for, joined with the runtime signals
// that fire in production (CLAUDE.md §5.2 items 4–6), minus anything people
// rejected (§6.4c).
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
	"fmt"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/correlate"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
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
	// Assist, when set, runs model assist (CLAUDE.md §6.4d) on one
	// repository's findings after the rules produced them. It runs in the
	// background: the list shows the rules' findings until it finishes and
	// never waits for it, and its result is dropped if the index or rules
	// changed meanwhile.
	Assist func(ctx context.Context, e *codestore.Entry, root string, fs []finding.Finding) []finding.Finding
	// Branches, when set, returns findings from on-demand branch scans.
	// They are listed with the others but never joined with production
	// signals, which come from the deployed code.
	Branches func() []finding.Finding
	// OnReaction, when set, is told about every Accept and Reject (for the
	// operations log).
	OnReaction func(it *Item, r graph.Reaction)
}

// Book is safe for concurrent use.
type Book struct {
	cfg   Config
	mu    sync.Mutex
	cache map[string]cached // by index path
	// assisting marks index paths with model assist in flight.
	assisting map[string]bool
}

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
	return &Book{cfg: cfg, cache: map[string]cached{}, assisting: map[string]bool{}}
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
	b.mu.Lock()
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
		return wrap(rt, reacts, checks, nil), err
	}
	code, cerr := b.Code(ctx)
	rt, err := b.cfg.Runtime("active")
	if err != nil {
		return nil, err
	}
	all := correlate.Join(code, rt, checks)
	if b.cfg.Branches != nil {
		all = append(all, b.cfg.Branches()...)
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
	return wrap(all, reacts, checks, keep), cerr
}

func wrap(fs []finding.Finding, reacts map[string]graph.Reaction, checks map[string]*rules.Check, keep func(Item) bool) []Item {
	out := make([]Item, 0, len(fs))
	for _, f := range fs {
		f.Severity = finding.SeverityOf(f)
		it := Item{Finding: f, Name: f.CheckID}
		if c := checks[f.CheckID]; c != nil && c.Name != "" {
			it.Name = c.Name
		}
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
	it.Reaction = &r
	if b.cfg.OnReaction != nil {
		b.cfg.OnReaction(it, r)
	}
	return it, nil
}
