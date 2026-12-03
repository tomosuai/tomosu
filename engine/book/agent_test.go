// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book

import (
	"context"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
)

func unexplained(id, check string) finding.Finding {
	return finding.Finding{ID: id, CheckID: check, Origin: finding.OriginRuntime,
		Location:      finding.Location{Repo: "demo/partners", File: "app.py", StartLine: 10, Symbol: "charge"},
		Evidence:      []finding.Evidence{{SignalID: check, Subject: "POST /charge", Summary: "now"}},
		Fix:           &finding.Fix{Kind: finding.FixGuidance, Guidance: "add a timeout"},
		Investigation: &finding.Investigation{Suspects: []finding.Suspect{{File: "app.py", Symbol: "charge", Score: 1}}}}
}

func agentFound(id, signal, category string) finding.Finding {
	return finding.Finding{ID: id, CheckID: finding.AICheckPrefix + category, Category: category, Origin: finding.OriginRuntime,
		Location:      finding.Location{Repo: "demo/partners", File: "app.py", StartLine: 12, Symbol: "charge"},
		Evidence:      []finding.Evidence{{SignalID: signal, Summary: "then", LinkDetail: "named by the agent"}},
		Fix:           &finding.Fix{Kind: finding.FixAIDraft, Patch: "--- a\n+++ b\n"},
		Investigation: &finding.Investigation{Signals: []string{signal}}}
}

// What model assist found replaces the runtime finding it was asked about,
// with the signal's latest numbers; causes in the same function and category
// found for different signals are listed once.
func TestAgentAnswersReplaceAndMerge(t *testing.T) {
	b := New(Config{Investigate: func(context.Context, *codestore.Entry, string, finding.Finding) []finding.Finding { return nil }})
	r1, r2 := unexplained("r1", "E02.http-500.runtime"), unexplained("r2", "R02.extreme-tail")
	b.agentRT[agentKey(r1)] = agentAnswer{At: time.Now(), Findings: []finding.Finding{agentFound("a1", "E02.http-500.runtime", "01")}}
	b.agentRT[agentKey(r2)] = agentAnswer{At: time.Now(), Findings: []finding.Finding{agentFound("a2", "R02.extreme-tail", "01"), agentFound("a3", "R02.extreme-tail", "18")}}
	out := b.agentCauses([]finding.Finding{r1, r2})
	if len(out) != 2 {
		t.Fatalf("want the merged 01 cause and the 18 cause, got %d: %+v", len(out), out)
	}
	m := out[0]
	if m.ID != "a1" || len(m.Investigation.Signals) != 2 || len(m.Evidence) != 2 {
		t.Fatalf("merged = %+v", m)
	}
	if m.Evidence[0].Summary != "now" || m.Evidence[0].LinkDetail != "named by the agent" {
		t.Fatalf("evidence should show the latest numbers and keep how it was linked: %+v", m.Evidence[0])
	}
	if out[1].ID != "a3" {
		t.Fatalf("second = %s", out[1].ID)
	}
}

// Without an answer the runtime finding stays as the rules left it.
func TestUnansweredRuntimeFindingStays(t *testing.T) {
	b := New(Config{Investigate: func(context.Context, *codestore.Entry, string, finding.Finding) []finding.Finding { return nil }})
	out := b.agentCauses([]finding.Finding{unexplained("r1", "E02.http-500.runtime")})
	if len(out) != 1 || out[0].ID != "r1" {
		t.Fatalf("out = %+v", out)
	}
}

// Answers survive a restart, so the model is not asked again.
func TestAgentAnswersAreKept(t *testing.T) {
	dir := t.TempDir()
	b := New(Config{DataDir: dir})
	r := unexplained("r1", "E02.http-500.runtime")
	b.mu.Lock()
	b.agentRT[agentKey(r)] = agentAnswer{At: time.Now(), Findings: []finding.Finding{agentFound("a1", "E02.http-500.runtime", "01")}}
	b.saveAgentCache()
	b.mu.Unlock()
	again := New(Config{DataDir: dir, Investigate: func(context.Context, *codestore.Entry, string, finding.Finding) []finding.Finding {
		t.Fatal("asked the model again")
		return nil
	}})
	if out := again.agentCauses([]finding.Finding{r}); len(out) != 1 || out[0].ID != "a1" {
		t.Fatalf("out = %+v", out)
	}
}
