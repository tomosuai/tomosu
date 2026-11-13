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
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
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
