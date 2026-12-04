// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package events

import (
	"testing"
	"time"
)

// Indexes reach the engine two ways: pulled from a bucket, or loaded from
// the data folder. Only pulls were charted, so an install with no bucket --
// which is most of them -- saw an empty frame forever.
func TestIndexChartShowsLoadsAndPulls(t *testing.T) {
	now := time.Now().UTC().Truncate(24 * time.Hour)
	es := []Event{
		{At: now, Kind: KindIndexPull, Count: 2, Label: "ok", Data: map[string]any{"how": "loaded"}},
		{At: now, Kind: KindIndexPull, Count: 5, Label: "ok", Detail: "s3://bucket"},
	}
	d := Build(es, now.Add(-24*time.Hour), now.Add(time.Hour))
	got := map[string]float64{}
	for _, s := range d.IndexPulls {
		for _, v := range s.Values {
			got[s.Name] += v
		}
	}
	if got["loaded"] != 2 {
		t.Errorf("loaded = %v, want the 2 indexes loaded from the folder (all: %v)", got["loaded"], got)
	}
	if got["downloaded"] != 5 {
		t.Errorf("downloaded = %v, want the 5 pulled from the bucket (all: %v)", got["downloaded"], got)
	}
	if d.LastIndexPull == nil {
		t.Error("the last change must be recorded whichever way the indexes arrived")
	}
}
