// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"testing"
	"time"
)

func TestHistoryKeepsChangesInTimeOrder(t *testing.T) {
	s := OpenStore(t.TempDir())
	now := time.Now().UTC().Truncate(time.Second)
	sc := func(p int) []Score {
		return []Score{{Handle: "h1", PRI: p, Indices: map[string]IndexScore{"fi": {Value: float64(p), HasData: true}}}}
	}
	_ = s.AppendHistory(sc(60), now.Add(-2*time.Hour))
	_ = s.AppendHistory(sc(60), now.Add(-time.Hour)) // unchanged and recent: not kept
	_ = s.AppendHistory(sc(70), now)
	_ = s.AppendHistory(sc(50), now.Add(-48*time.Hour)) // a past scan falls into place
	h := s.History()["h1"]
	if len(h) != 3 || h[0].PRI != 50 || h[1].PRI != 60 || h[2].PRI != 70 || h[2].Indices["fi"] != 70 {
		t.Fatalf("history: %+v", h)
	}
	s.LogTransfer(Transfer{What: "PRI measurements", Detail: "x"})
	_ = s.ClearSession()
	if len(s.History()) != 0 {
		t.Error("signing out forgets that person's score history")
	}
	if ts := s.Transfers(now.Add(-time.Hour)); len(ts) != 1 || ts[0].What != "PRI measurements" {
		t.Errorf("what was sent stays for the audit after sign-out: %+v", ts)
	}
}
