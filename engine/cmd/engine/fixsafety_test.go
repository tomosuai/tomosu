// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/fixsafety"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/notify"
	"github.com/tomosuai/tomosu/engine/outcome"
)

// standInCloud plays Tomosu cloud's outcomes side:
// it records what it is sent and judges every fix it hears about as
// regressed, asking for an alert, a reopen and an automatic revert.
type standInCloud struct {
	mu       sync.Mutex
	entitled bool
	bodies   []string
	fixes    map[string]bool
}

func (c *standInCloud) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !c.entitled {
			w.WriteHeader(http.StatusPaymentRequired)
			io.WriteString(w, `{"error":"not_entitled"}`)
			return
		}
		switch r.URL.Path {
		case "/api/v1/outcomes":
			b, _ := io.ReadAll(r.Body)
			c.bodies = append(c.bodies, string(b))
			var p fixsafety.Payload
			json.Unmarshal(b, &p)
			for _, e := range p.Events {
				c.fixes[e.Fix] = true
			}
			io.WriteString(w, `{"accepted":1}`)
		case "/api/v1/verdicts":
			v := fixsafety.Verdicts{Cursor: "c1"}
			for f := range c.fixes {
				v.Verdicts = append(v.Verdicts, fixsafety.Verdict{Fix: f, At: time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC), Verdict: fixsafety.VerdictRegressed,
					Confidence: 0.9, Summary: map[string]string{"error_rate_change": "+40%"},
					Actions: []string{fixsafety.ActionAlert, fixsafety.ActionReopen, fixsafety.ActionAutoRevert}})
			}
			json.NewEncoder(w).Encode(v)
		default:
			http.NotFound(w, r)
		}
	})
}

func TestFixSafetySyncActsOnVerdicts(t *testing.T) {
	cloud := &standInCloud{fixes: map[string]bool{}}
	srv := httptest.NewServer(cloud.handler(t))
	defer srv.Close()
	dir := t.TempDir()

	st := cloudclient.OpenStore(dir)
	if err := st.SaveSession(cloudclient.Session{CloudURL: srv.URL, Token: "tok", Email: "dev@example.com", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	link := cloudclient.New(cloudclient.Config{Options: cloudclient.Options{URL: srv.URL, Timeout: 2 * time.Second}}, st, nil)

	merged := time.Now().Add(-3 * time.Hour)
	rec := fixpr.Record{FindingID: "f-1", CheckID: "01.external-call-timeouts", Repo: "acme/shop", Number: 7, URL: "https://github.com/acme/shop/pull/7",
		State: fixpr.StateMerged, OpenedAt: merged.Add(-time.Hour), MergedAt: &merged}
	prs := fixpr.OpenStore(dir)
	prs.Put(rec)
	tracker := outcome.Open(dir, outcome.Sources{PRs: prs.List})

	gst, err := graph.Open(dir + "/graph.db")
	if err != nil {
		t.Fatal(err)
	}
	defer gst.Close()

	var alerts []notify.Message
	var reverts []fixpr.RevertRequest
	cfg := &config.Config{}
	cfg.FixSafety.AutoRevert = true
	cfg.Notify.SlackWebhook = "https://hooks.example/x"
	s := &fixSafetyService{store: fixsafety.OpenStore(dir), tracker: tracker, link: link, graph: gst, prs: prs, cfg: func() *config.Config { return cfg },
		console: "http://127.0.0.1:7600", now: time.Now,
		openRevert: func(_ context.Context, r fixpr.RevertRequest) (*fixpr.Record, error) {
			reverts = append(reverts, r)
			return &fixpr.Record{FindingID: r.Fix.FindingID, Repo: r.Fix.Repo, Number: 8, URL: "https://github.com/acme/shop/pull/8", AutoMerge: r.AutoMerge}, nil
		},
		notifier: func(notify.Config) interface {
			Send(context.Context, notify.Message) error
		} {
			return sendFunc(func(_ context.Context, m notify.Message) error { alerts = append(alerts, m); return nil })
		}}
	// Automatic revert with no GitHub App connected still needs a token:
	// the stand-in opener does not, so give the service a fake one.
	s.gh = nil
	ctx := context.Background()

	// Without the paid plan: nothing beyond the one refused call, locked.
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Entitled() || s.store.Entitled() != fixsafety.EntitledNo || len(cloud.bodies) != 0 {
		t.Fatalf("not entitled: %v %q %d", s.Entitled(), s.store.Entitled(), len(cloud.bodies))
	}
	// The channel off: nothing is sent at all.
	off := false
	cfg.Cloud.Channels.Outcomes = &off
	cloud.entitled = true
	if err := s.Sync(ctx); err != nil || len(cloud.bodies) != 0 || s.store.Entitled() != fixsafety.EntitledOff {
		t.Fatalf("channel off: %v %d %q", err, len(cloud.bodies), s.store.Entitled())
	}
	cfg.Cloud.Channels.Outcomes = nil

	// With it: the events go, the verdict comes back and is acted on.
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if !s.Entitled() || len(cloud.bodies) != 1 {
		t.Fatalf("entitled %v, %d uploads", s.Entitled(), len(cloud.bodies))
	}
	for _, bad := range []string{"acme", "shop", "f-1", "pull/7"} {
		if strings.Contains(cloud.bodies[0], bad) {
			t.Errorf("the upload names %q: %s", bad, cloud.bodies[0])
		}
	}
	v, ok := s.Verdict("f-1")
	if !ok || v.Verdict != fixsafety.VerdictRegressed {
		t.Fatalf("verdict %+v", v)
	}
	if re, _ := gst.Reopened(); re["f-1"].Reaction != graph.ReactionReopened || !strings.Contains(re["f-1"].Note, "+40%") {
		t.Errorf("not reopened: %+v", re)
	}
	if len(alerts) != 1 || !strings.Contains(alerts[0].Link, "/recs/f-1") {
		t.Errorf("alerts %+v", alerts)
	}
	// No GitHub App: the automatic revert cannot get a token and says so;
	// with a person's token, Revert works and asks for no auto-merge.
	if len(reverts) != 0 {
		t.Errorf("automatic revert ran without GitHub: %+v", reverts)
	}
	got, err := s.Revert(ctx, "f-1", "person-token", "octo")
	if err != nil || got.Number != 8 || len(reverts) != 1 || reverts[0].AutoMerge || reverts[0].Token != "person-token" || !strings.Contains(reverts[0].Why, "Regressed") {
		t.Fatalf("revert %v %+v %+v", err, got, reverts)
	}

	// A second sync sends nothing new and repeats no action.
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if len(cloud.bodies) != 1 || len(alerts) != 1 {
		t.Errorf("repeated: %d uploads, %d alerts", len(cloud.bodies), len(alerts))
	}

	// Rule ids: a catalogue rule as it is, anything else (the customer's
	// own rules) as "custom", as in the learning signals.
	c := fixsafety.Coder{Salt: []byte("salt")}
	for _, e := range s.events(c) {
		if e.Rule != "custom" {
			t.Errorf("an unknown rule id is sent as it is: %q", e.Rule)
		}
	}
	s.known = func(id string) bool { return id == "01.external-call-timeouts" }
	for _, e := range s.events(c) {
		if e.Rule != "01.external-call-timeouts" {
			t.Errorf("a catalogue rule id: %q", e.Rule)
		}
	}

	// With the cloud turned off, fix safety sends and fetches nothing.
	calls := len(cloud.bodies)
	s.link = cloudclient.New(cloudclient.Config{Options: cloudclient.Options{URL: srv.URL, Timeout: 2 * time.Second},
		Off: func() string { return "cloud.enabled is false" }}, st, nil)
	prs.Put(fixpr.Record{FindingID: "f-2", CheckID: "01.external-call-timeouts", Repo: "acme/shop", Number: 9, State: fixpr.StateMerged, OpenedAt: merged, MergedAt: &merged})
	if err := s.Sync(ctx); err != nil || len(cloud.bodies) != calls {
		t.Errorf("cloud off: %v, %d uploads", err, len(cloud.bodies)-calls)
	}
}

type sendFunc func(context.Context, notify.Message) error

func (f sendFunc) Send(ctx context.Context, m notify.Message) error { return f(ctx, m) }
