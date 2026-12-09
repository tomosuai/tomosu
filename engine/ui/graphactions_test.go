// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/rules"
)

type listRecs struct{ items []book.Item }

func (l listRecs) List(context.Context, book.Filter) ([]book.Item, error) { return l.items, nil }
func (l listRecs) Get(context.Context, string) (*book.Item, error)        { return nil, nil }
func (l listRecs) React(context.Context, string, string, string, string, string) (*book.Item, error) {
	return nil, nil
}
func (l listRecs) Count(context.Context) (book.Counts, error) { return book.Counts{}, nil }
func (l listRecs) Checks() map[string]*rules.Check            { return nil }

type listPRs struct {
	FixPRs
	recs []fixpr.Record
}

func (l listPRs) List() ([]fixpr.Record, error) { return l.recs, nil }

func TestGraphActions(t *testing.T) {
	recs := listRecs{items: []book.Item{
		{Name: "Retry without backoff", Finding: finding.Finding{ID: "f-1", CheckID: "01.retry-backoff", Severity: "Critical", Origin: finding.OriginBoth,
			Location: finding.Location{Repo: "demo/shop", File: "app.py", Symbol: "charge"}}},
		{Name: "Logs without trace ids", Finding: finding.Finding{ID: "f-2", CheckID: "02.trace-ids", Severity: "Low", Origin: finding.OriginPreMerge,
			Location: finding.Location{Repo: "demo/shop", File: "app.py", Symbol: "charge", StartLine: 70}}},
	}}
	prs := listPRs{recs: []fixpr.Record{{FindingID: "f-9", Repo: "demo/shop", Number: 41, URL: "https://example.invalid/pr/41", State: fixpr.StateOpen, OpenedAt: time.Now().Add(-3 * time.Hour)}}}
	h, err := Handler(Config{Runtime: reportRuntime{}, Token: testToken, Graph: fixedGraph{demoGraph("f-1", 0)}, Recs: recs, FixPRs: prs})
	if err != nil {
		t.Fatal(err)
	}
	page := getPage(t, h, "/graph")
	for _, want := range []string{"Needs you · 3", "FIX NOW · RUNTIME", "Retry without backoff", `class="gbtnt"`, `href="/findings/f-1"`, "PREVENT · PRE-MERGE",
		"Fix PR #41 waiting", "Open PR ↗", `class="gae"`, "first because:", `<g transform="translate(350,0)">`} {
		if !strings.Contains(page, want) {
			t.Errorf("system map lacks %q", want)
		}
	}
	// Production first: the runtime finding comes before the pre-merge one.
	if strings.Index(page, "Retry without backoff") > strings.Index(page, "Logs without trace ids") {
		t.Error("a finding seen in production must rank above a pre-merge one")
	}
	// The area view keeps the area's own actions; ?actions=off hides them.
	area := getPage(t, h, "/graph?area=Checkout")
	if !strings.Contains(area, "Needs you · 2") || strings.Contains(area, "Fix PR #41") {
		t.Error("the area view shows only that area's actions")
	}
	if off := getPage(t, h, "/graph?actions=off"); strings.Contains(off, "Needs you") {
		t.Error("actions=off hides the column")
	}
	// The code view stays as it was.
	if code := getPage(t, h, "/graph?focus=svc%3A7"); strings.Contains(code, "Needs you") {
		t.Error("the code view has no action column")
	}
	// The API lists them, ranked, with lanes.
	req := httptest.NewRequest(http.MethodGet, "/api/graph/actions", nil)
	req.RemoteAddr, req.Host = "127.0.0.1:1234", "localhost:7600" // the engine's own computer
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out struct {
		Total   int            `json:"total"`
		Lanes   map[string]int `json:"lanes"`
		Actions []Action       `json:"actions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Total != 3 || out.Lanes[LaneFixNow] != 1 || out.Lanes[LaneInFlight] != 1 || out.Actions[0].Href != "/findings/f-1" {
		t.Fatalf("api = %s (%v)", rec.Body.String(), err)
	}
	if out.Actions[0].Area != "Checkout" || out.Actions[0].Why == "" {
		t.Errorf("top action = %+v", out.Actions[0])
	}
}

func TestGraphActionsNone(t *testing.T) {
	h, _ := Handler(Config{Runtime: reportRuntime{}, Token: testToken, Graph: fixedGraph{demoGraph("f-1", 0)}})
	if page := getPage(t, h, "/graph"); strings.Contains(page, "Needs you") || !strings.Contains(page, `<g transform="translate(0,0)">`) {
		t.Error("with nothing to do the graph looks as before")
	}
}
