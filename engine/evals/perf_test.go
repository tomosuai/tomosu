// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package evals

import "testing"

func TestPerfRegressions(t *testing.T) {
	old := Perf{IndexRatio: 1, EvalRatio: 1, PeakHeapMB: 400}
	if r := (Perf{IndexRatio: 1.1, EvalRatio: 0.5, PeakHeapMB: 450}).regressions(old); len(r) != 0 {
		t.Fatalf("within tolerance, got %v", r)
	}
	if r := (Perf{IndexRatio: 1.2, EvalRatio: 1.3, PeakHeapMB: 500}).regressions(old); len(r) != 3 {
		t.Fatalf("want 3 regressions, got %v", r)
	}
	if r := (Perf{IndexRatio: 5}).regressions(Perf{}); len(r) != 0 {
		t.Fatalf("no baseline must not fail, got %v", r)
	}
}

func TestCalibrationRuns(t *testing.T) {
	d, err := calibrate()
	if err != nil || d <= 0 {
		t.Fatalf("calibrate: %v %v", d, err)
	}
}
