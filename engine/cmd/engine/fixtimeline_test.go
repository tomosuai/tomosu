// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/fixpr"
)

func TestFixTimelineCLI(t *testing.T) {
	data := t.TempDir()
	var out, errw bytes.Buffer
	if err := run([]string{"fix", "timeline", "--data-dir", data}, &out, &errw); err != nil || !strings.Contains(out.String(), "No fix pull requests yet") {
		t.Fatalf("empty: %v %s", err, out.String())
	}
	merged := time.Now().Add(-time.Hour)
	st := fixpr.OpenStore(data)
	if _, err := st.Put(fixpr.Record{FindingID: "f-1", CheckID: "01.timeout", Repo: "acme/shop", Number: 3, State: fixpr.StateMerged, OpenedAt: merged.Add(-time.Hour), MergedAt: &merged}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"fix", "timeline", "--data-dir", data, "f-1"}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"f-1", "acme/shop#3", "✓ merged", "unlock to get this feature", "production checked after the deploy"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("timeline lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := run([]string{"fix", "timeline", "--data-dir", data, "--json"}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	var j struct {
		Timelines []struct {
			Stage string `json:"stage"`
		} `json:"timelines"`
		PaidSteps string `json:"paid_steps"`
	}
	if err := json.Unmarshal(out.Bytes(), &j); err != nil || len(j.Timelines) != 1 || j.Timelines[0].Stage != "merged" || j.PaidSteps != "locked" {
		t.Fatalf("json: %v %s", err, out.String())
	}
	if err := run([]string{"fix", "timeline", "--data-dir", data, "nope"}, &out, &errw); err == nil {
		t.Fatal("unknown finding is an error")
	}
}
