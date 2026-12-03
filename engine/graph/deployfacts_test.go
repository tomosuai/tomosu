// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import "testing"

// A version that started serving in the recent window is compared with the
// versions that served the baseline.
func TestDeployFacts(t *testing.T) {
	base, recent := verStats{}, verStats{}
	base.add("v1", 1000, 5, 50000, `{"type:Timeout":5}`)
	recent.add("v1", 100, 1, 5000, "")
	recent.add("v2", 400, 40, 60000, `{"type:Timeout":10,"type:KeyError":30}`)
	f := deployFacts(recent, base)
	if f["new_version"] != "v2" || f["new_version_count"] != int64(400) {
		t.Fatalf("new version: %v", f)
	}
	if f["new_version_error_rate"].(float64) != 0.1 || f["old_version_error_rate"].(float64) != 0.005 {
		t.Errorf("error rates: %v %v", f["new_version_error_rate"], f["old_version_error_rate"])
	}
	if f["new_version_avg_ms"].(float64) != 150 || f["old_version_avg_ms"].(float64) != 50 {
		t.Errorf("latency: %v %v", f["new_version_avg_ms"], f["old_version_avg_ms"])
	}
	if nt := f["new_error_types"].([]any); len(nt) != 1 || nt[0] != "KeyError" {
		t.Errorf("new error types: %v", nt)
	}
	// Nothing new serving: empty facts, the baseline still described.
	f = deployFacts(verStats{"v1": {count: 10, types: map[string]int64{}}}, base)
	if f["new_version"] != "" || f["old_version_error_rate"].(float64) != 0.005 {
		t.Errorf("no deploy: %v", f)
	}
	// No baseline: nothing to compare.
	if f = deployFacts(recent, verStats{}); f["new_version"] != "" {
		t.Errorf("no baseline: %v", f)
	}
}
