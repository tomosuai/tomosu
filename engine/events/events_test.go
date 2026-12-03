// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package events

import (
	"testing"
	"time"
)

func TestLogAndDashboard(t *testing.T) {
	s, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	s.SetNow(func() time.Time { return now })
	day := func(d int) time.Time { return now.AddDate(0, 0, -d) }
	err = s.Add(
		Event{At: day(3), Kind: KindScan, Repo: "a", Count: 3, Data: Snapshot(map[string]int{"Pre-merge review": 3}, map[string]int{"01": 2, "13": 1}, nil)},
		Event{At: day(1), Kind: KindFindings, Repo: "a", Count: 4, Data: Snapshot(map[string]int{"Pre-merge review": 2, "Pre-merge + Runtime": 2}, map[string]int{"01": 3, "13": 1}, map[string]int{"shop": 4})},
		Event{At: day(1), Kind: KindReaction, Repo: "a", Category: "01", Service: "shop", Label: "accepted", Data: map[string]any{"fix_source": "template", "time_to_fix_hours": 5.0}},
		Event{At: day(0), Kind: KindReaction, Repo: "a", Category: "13", Label: "rejected", Detail: "false-positive"},
		Event{At: day(0), Kind: KindModelRun, Data: map[string]any{"requests": 4.0, "request_budget": 30.0, "confirmed": 3.0}},
		Event{At: day(2), Kind: KindIndexPull, Count: 2, Detail: "s3://x"},
		Event{At: day(400), Kind: KindScan, Repo: "old"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(); err != nil {
		t.Fatal(err)
	}
	es, _ := s.Query(Filter{Since: day(7)})
	if len(es) != 6 {
		t.Fatalf("want 6 events after pruning, got %d", len(es))
	}
	d := Build(es, day(7), now)
	h := d.Headline
	if h.Open != 4 || h.SeenInProd != 2 || h.Accepted != 1 || h.Rejected != 1 || h.AcceptRate != 0.5 || h.MedianTTFHrs != 5 || h.ModelRequests != 4 {
		t.Errorf("headline %+v", h)
	}
	if d.FixSources["template"] != 1 || d.RejectReasons["false-positive"] != 1 || d.AgentOutcomes["confirmed"] != 3 || d.LastIndexPull == nil {
		t.Errorf("dashboard %+v", d)
	}
	if len(d.ByCategory) == 0 || d.ByCategory[0].Name != "01" || d.ByCategory[0].Open != 3 || d.ByCategory[0].Fixed != 1 {
		t.Errorf("by category %+v", d.ByCategory)
	}
	if seeded, _ := s.Seeded("x"); seeded {
		t.Error("first call must not be seeded")
	}
	if seeded, _ := s.Seeded("x"); !seeded {
		t.Error("second call must be seeded")
	}
	if r, _, _ := s.Facets(); len(r) != 1 || r[0] != "a" {
		t.Errorf("facets %v", r)
	}
}
