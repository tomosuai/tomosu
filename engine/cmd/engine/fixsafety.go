// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/fixsafety"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/notify"
	"github.com/tomosuai/tomosu/engine/outcome"
	"github.com/tomosuai/tomosu/engine/signals"
)

// fixSafetyService carries out fix safety's paid steps on this side: it
// sends Tomosu cloud what happened to accepted fixes and how their services
// behaved before and after each deploy, reads back the verdicts, and acts on
// them: an alert, the finding reopened, a revert pull request prepared or,
// with automatic revert on, opened. Without a sign-in, with the channel off
// or without the paid plan it sends nothing and changes nothing.
type fixSafetyService struct {
	store   *fixsafety.Store
	tracker *outcome.Tracker
	link    *cloudclient.Link
	graph   *graph.Store
	recs    *book.Book
	prs     *fixpr.Store
	gh      *ghapp.Store
	cfg     func() *config.Config
	console string // the console's address, for links in alerts
	now     func() time.Time
	// openRevert is replaceable in tests.
	openRevert func(ctx context.Context, r fixpr.RevertRequest) (*fixpr.Record, error)
	// notifier is replaceable in tests; nil builds one from the settings.
	notifier func(notify.Config) interface {
		Send(context.Context, notify.Message) error
	}
	logf  func(format string, a ...any)
	evlog *events.Store
	// known says a rule id is in the catalogue (community or Pro); other
	// ids (the customer's own rules) are sent as "custom", as in the
	// learning signals. nil sends every id as "custom".
	known func(string) bool
}

func (s *fixSafetyService) conf() *config.Config {
	if s.cfg != nil {
		if c := s.cfg(); c != nil {
			return c
		}
	}
	return &config.Config{}
}

// coder makes the opaque codes, with this install's secret salt.
func (s *fixSafetyService) coder() (fixsafety.Coder, string, error) {
	id, err := s.link.Identity()
	if err != nil {
		return fixsafety.Coder{}, "", err
	}
	return fixsafety.Coder{Salt: id.Salt}, id.InstallID, nil
}

// events builds every event the timelines give now.
func (s *fixSafetyService) events(c fixsafety.Coder) []fixsafety.Event {
	var windows fixsafety.Windows
	if s.graph != nil {
		windows = func(svc string, from, to time.Time) ([]float64, []float64, []float64, time.Time, bool) {
			m, err := s.graph.ServiceSeries(svc, from, to)
			if err != nil || m == nil {
				return nil, nil, nil, time.Time{}, false
			}
			return m.Requests, m.ErrorRate, m.AvgMs, m.From, true
		}
	}
	rule := func(id string) (string, int, string, string) {
		if s.recs == nil {
			return "", 0, "", ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		it, err := s.recs.Get(ctx, id)
		if err != nil || it == nil {
			return "", 0, "", ""
		}
		src := "template"
		if it.Fix != nil && it.Fix.Kind == "ai-draft" {
			src = "ai-drafted"
		}
		return it.CheckID, it.CheckVersion, src, languageOf(it.Location.File)
	}
	es := fixsafety.Build(s.tracker.All(), c, windows, rule, s.now())
	// A customer's own rule ids may name their systems: never send them.
	for i := range es {
		es[i].Rule = signals.CheckID(es[i].Rule, s.known)
	}
	return es
}

// Sync sends what is new and acts on the verdicts. It returns the error a
// person would want to see on Setup health ("" when all went well).
func (s *fixSafetyService) Sync(ctx context.Context) error {
	if s.link == nil || !s.link.Status().SignedIn || s.link.Off() != "" {
		return nil
	}
	if !config.On(s.conf().Cloud.Channels.Outcomes) {
		s.store.SetEntitled(fixsafety.EntitledOff)
		return nil
	}
	if s.store.Entitled() == fixsafety.EntitledOff {
		s.store.SetEntitled(fixsafety.EntitledUnknown)
	}
	c, install, err := s.coder()
	if err != nil {
		return err
	}
	unsent := s.store.Unsent(s.events(c))
	for len(unsent) > 0 || s.store.Entitled() == fixsafety.EntitledUnknown {
		batch := unsent
		if len(batch) > 200 {
			batch = batch[:200]
		}
		if batch == nil {
			batch = []fixsafety.Event{}
		}
		err := s.link.SendOutcomes(ctx, fixsafety.Payload{Install: install, Events: batch},
			fmt.Sprintf("%d fix outcome event(s): stages, times and service numbers by code; no code, names or paths.", len(batch)))
		if errors.Is(err, cloudclient.ErrNotEntitled) {
			s.store.SetEntitled(fixsafety.EntitledNo)
			s.store.SetSync(s.now(), "")
			return nil
		}
		if err != nil {
			s.store.SetSync(s.now(), err.Error())
			return err
		}
		s.store.SetEntitled(fixsafety.EntitledYes)
		s.store.MarkSent(batch, s.now())
		unsent = unsent[len(batch):]
	}
	var v fixsafety.Verdicts
	if err := s.link.FetchVerdicts(ctx, s.store.Cursor(), &v); err != nil {
		if errors.Is(err, cloudclient.ErrNotEntitled) {
			s.store.SetEntitled(fixsafety.EntitledNo)
			return nil
		}
		s.store.SetSync(s.now(), err.Error())
		return err
	}
	s.store.AddVerdicts(v)
	s.act(ctx, c)
	s.store.SetSync(s.now(), "")
	return nil
}

// act carries out the actions of the latest verdicts, once each.
func (s *fixSafetyService) act(ctx context.Context, c fixsafety.Coder) {
	byCode := map[string]outcome.Timeline{}
	for _, t := range s.tracker.All() {
		byCode[c.Code("fix", t.FindingID)] = t
	}
	for code, v := range s.store.All() {
		t, ok := byCode[code]
		if !ok || v.Verdict != fixsafety.VerdictRegressed {
			continue
		}
		words := fixsafety.Words(v)
		if v.Has(fixsafety.ActionReopen) && !s.store.Acted(v, fixsafety.ActionReopen, true) && s.graph != nil {
			_ = s.graph.AddReaction(graph.Reaction{FindingID: t.FindingID, CheckID: t.CheckID, Reaction: graph.ReactionReopened,
				Note: words, Source: "fix-safety", At: s.now()})
		}
		if v.Has(fixsafety.ActionAlert) && !s.store.Acted(v, fixsafety.ActionAlert, false) {
			if s.alert(ctx, t, words) {
				s.store.Acted(v, fixsafety.ActionAlert, true)
			}
		}
		auto := v.Has(fixsafety.ActionAutoRevert) && s.conf().FixSafety.AutoRevert
		if auto && !s.store.Acted(v, fixsafety.ActionAutoRevert, false) {
			var rec *fixpr.Record
			if err := s.revertInto(ctx, t.FindingID, "", words, true, &rec); err == nil {
				s.record(rec, "automatic revert")
				s.store.Acted(v, fixsafety.ActionAutoRevert, true)
			} else if s.logf != nil {
				s.logf("fix safety: automatic revert of %s: %v", t.FindingID, err)
			}
		}
	}
}

func (s *fixSafetyService) alert(ctx context.Context, t outcome.Timeline, words string) bool {
	nc := s.conf().Notify
	cfg := notify.Config{SlackWebhook: nc.SlackWebhook, EmailTo: nc.EmailTo, EmailFrom: nc.EmailFrom, SMTPURL: nc.SMTPURL}
	if !cfg.On() {
		return true // nowhere to send: the console shows it
	}
	var n interface {
		Send(context.Context, notify.Message) error
	} = notify.New(cfg)
	if s.notifier != nil {
		n = s.notifier(cfg)
	}
	link := ""
	if s.console != "" {
		link = s.console + "/recs/" + t.FindingID
	}
	err := n.Send(ctx, notify.Message{Title: "A fix made production worse: " + t.CheckID,
		Text: words + ". The finding is open again and a revert pull request is ready in the console.", Link: link})
	if err != nil && s.logf != nil {
		s.logf("fix safety: alert: %v", err)
	}
	return err == nil
}

// Verdict is the latest verdict for a finding's fix, for the console.
func (s *fixSafetyService) Verdict(findingID string) (fixsafety.Verdict, bool) {
	if s.link == nil {
		return fixsafety.Verdict{}, false
	}
	c, _, err := s.coder()
	if err != nil {
		return fixsafety.Verdict{}, false
	}
	return s.store.Verdict(c.Code("fix", findingID))
}

// Entitled says whether the paid steps are unlocked.
func (s *fixSafetyService) Entitled() bool { return s.store.Entitled() == fixsafety.EntitledYes }

// Revert opens the revert pull request of a finding's merged fix, as the
// person who clicked (token) or, for automatic revert, with the customer's
// own GitHub App.
func (s *fixSafetyService) Revert(ctx context.Context, findingID, token, actor string) (*fixpr.Record, error) {
	why := ""
	if v, ok := s.Verdict(findingID); ok {
		why = fixsafety.Words(v)
	}
	var rec *fixpr.Record
	err := s.revertInto(ctx, findingID, token, why, false, &rec)
	if err == nil {
		s.record(rec, actor)
	}
	return rec, err
}

// record writes a revert pull request to the activity log, with who.
func (s *fixSafetyService) record(rec *fixpr.Record, actor string) {
	if s.evlog == nil || rec == nil {
		return
	}
	_ = s.evlog.Add(events.Event{Kind: events.KindFixPR, Label: "revert", Repo: rec.Repo, CheckID: rec.CheckID, Actor: actor, Source: "run",
		Detail: rec.URL, Data: map[string]any{"number": rec.Number, "url": rec.URL, "fix_source": "revert", "auto_merge": rec.AutoMerge}})
}

func (s *fixSafetyService) revertInto(ctx context.Context, findingID, token, why string, auto bool, out **fixpr.Record) error {
	fix := s.prs.ForFinding(findingID)
	if fix == nil || fix.MergedAt == nil {
		return errors.New("this finding's fix pull request has not merged")
	}
	var hosts ghapp.Hosts
	if s.gh != nil {
		if a := s.gh.App(); a != nil {
			hosts = a.Hosts()
			if token == "" {
				t, err := ghapp.NewClient(hosts).InstallationToken(ctx, a, fix.Repo)
				if err != nil {
					return err
				}
				token = t
			}
		}
	}
	if token == "" {
		return errors.New("GitHub is not connected")
	}
	open := s.openRevert
	if open == nil {
		open = fixpr.OpenRevert
	}
	rec, err := open(ctx, fixpr.RevertRequest{Fix: *fix, Hosts: hosts, Token: token, Why: why, AutoMerge: auto})
	if err != nil {
		return err
	}
	if out != nil {
		*out = rec
	}
	return nil
}

// run syncs every interval while the engine runs.
func (s *fixSafetyService) run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := s.Sync(c); err != nil && s.logf != nil {
			s.logf("fix safety: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Status is the fix-safety line on Setup health.
func (s *fixSafetyService) Status() fixsafety.Status { return s.store.Status() }

// languageOf names a file's language by its extension, for the coarse
// context outcomes carry.
func languageOf(file string) string {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".py":
		return "python"
	case ".js", ".mjs", ".cjs", ".jsx":
		return "javascript"
	case ".ts", ".tsx":
		return "typescript"
	case ".go":
		return "go"
	case ".rs":
		return "rust"
	}
	return ""
}
