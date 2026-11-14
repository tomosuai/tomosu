package main

// Fix pull requests in the running engine: Accept opens one as the signed-in
// person (fixpr), they are kept in the data folder, logged for the
// dashboard, and their status is checked on GitHub with the app's own
// installation token, so merges show up without anyone signed in.

import (
	"context"
	"errors"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/ui"
)

type fixPRService struct {
	store *fixpr.Store
	gh    *ghapp.Store
	recs  *book.Book
	eval  *rules.Evaluator
	rules func() ([]*rules.Check, string)
	evlog *events.Store
}

var _ ui.FixPRs = (*fixPRService)(nil)

func (s *fixPRService) Open(ctx context.Context, it *book.Item, token, login, link string) (*fixpr.Record, error) {
	a := s.gh.App()
	if a == nil {
		return nil, errors.New("GitHub is not connected")
	}
	checks, version := s.rules()
	var check *rules.Check
	for _, c := range checks {
		if c.ID == it.CheckID {
			check = c
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	src := "template"
	if it.Fix != nil && it.Fix.Kind == "ai-draft" {
		src = "ai-drafted"
	}
	rec, err := fixpr.Open(ctx, fixpr.Request{Finding: it.Finding, Check: check, Eval: s.eval, RulesVersion: version,
		Hosts: a.Hosts(), Token: token, Login: login, Link: link, FixSource: src})
	if err != nil {
		return nil, err
	}
	return rec, s.Record(*rec)
}

func (s *fixPRService) Record(rec fixpr.Record) error {
	isNew, err := s.store.Put(rec)
	if err != nil || !isNew {
		return err
	}
	s.log("opened", rec)
	return nil
}

func (s *fixPRService) log(label string, rec fixpr.Record) {
	if s.evlog == nil {
		return
	}
	data := map[string]any{"number": rec.Number, "url": rec.URL, "fix_source": rec.FixSource, "auto_merge": rec.AutoMerge}
	if h := rec.HoursToMerge(); h > 0 {
		data["hours_to_merge"] = h
	}
	_ = s.evlog.Add(events.Event{Kind: events.KindFixPR, Label: label, Repo: rec.Repo, CheckID: rec.CheckID, Category: rec.Category,
		Actor: rec.OpenedBy, Source: "run", Detail: rec.URL, Data: data})
}

func (s *fixPRService) List() ([]fixpr.Record, error)      { return s.store.List() }
func (s *fixPRService) ForFinding(id string) *fixpr.Record { return s.store.ForFinding(id) }

func (s *fixPRService) Refresh(ctx context.Context) error {
	a := s.gh.App()
	if a == nil {
		return errors.New("GitHub is not connected")
	}
	cl := ghapp.NewClient(a.Hosts())
	changed, err := s.store.Refresh(ctx, a.Hosts(), func(ctx context.Context, repo string) (string, error) {
		return cl.InstallationToken(ctx, a, repo)
	})
	for _, r := range changed {
		s.log(r.State, r)
	}
	return err
}

// watch checks open pull requests every interval while the engine runs.
func (s *fixPRService) watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.gh.App() == nil {
				continue
			}
			rs, _ := s.store.List()
			open := false
			for _, r := range rs {
				open = open || r.State == fixpr.StateOpen
			}
			if open {
				c, cancel := context.WithTimeout(ctx, 2*time.Minute)
				_ = s.Refresh(c)
				cancel()
			}
		}
	}
}

// branchScanner scans branches for the console (Scan a branch).
type branchScanner struct {
	store *ghscan.Store
	gh    *ghapp.Store
	eval  *rules.Evaluator
	rules func() ([]*rules.Check, string)
	evlog *events.Store
	// assist runs model assist over a branch scan's findings. Nil when no
	// model is configured, which is why the console offers the choice only
	// when AssistAvailable says so.
	assist    func(ctx context.Context, idx *indexer.Index, root string, fs []finding.Finding) ([]finding.Finding, string)
	modelName string
}

// AssistAvailable reports whether a model is configured, so the scan page
// can offer model assist instead of a checkbox that would do nothing.
func (b branchScanner) AssistAvailable() bool { return b.assist != nil }

// ModelName is the provider and model a scan would ask.
func (b branchScanner) ModelName() string { return b.modelName }

func (b branchScanner) hosts() (ghapp.Hosts, error) {
	a := b.gh.App()
	if a == nil {
		return ghapp.Hosts{}, errors.New("GitHub is not connected")
	}
	return a.Hosts(), nil
}

func (b branchScanner) Branches(ctx context.Context, token, repo string) ([]ghscan.Branch, string, error) {
	h, err := b.hosts()
	if err != nil {
		return nil, "", err
	}
	return ghscan.Branches(ctx, h, token, repo)
}

func (b branchScanner) Scan(ctx context.Context, token, repo, branch, by string, assist bool) (*ghscan.Scan, error) {
	h, err := b.hosts()
	if err != nil {
		return nil, err
	}
	checks, version := b.rules()
	req := ghscan.Request{Hosts: h, Token: token, Repo: repo, Branch: branch, By: by, Checks: checks, RulesVersion: version, Eval: b.eval}
	if assist && b.assist != nil {
		req.Assist = b.assist
	}
	sc, err := ghscan.Run(ctx, req)
	if err != nil {
		return nil, err
	}
	if b.evlog != nil {
		d := snapshotOf(sc.Findings)
		d["branch"], d["files"] = branch, sc.Files
		_ = b.evlog.Add(events.Event{Kind: events.KindScan, Repo: repo, Source: "branch scan", Actor: by, Label: branch, Detail: "branch " + branch, Count: len(sc.Findings), Data: d})
	}
	return sc, b.store.Put(*sc)
}

func (b branchScanner) Scans() []ghscan.Scan             { return b.store.List() }
func (b branchScanner) Remove(repo, branch string) error { return b.store.Remove(repo, branch) }
