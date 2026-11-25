package book

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/indexer"
)

// indexed is a code store holding one index of demo/partners.
func indexed(t *testing.T) *codestore.Store {
	t.Helper()
	dir := t.TempDir()
	js, _ := json.Marshal(indexer.Index{SchemaVersion: indexer.SchemaVersion, Repo: "demo/partners", Commit: "c1"})
	if err := os.WriteFile(filepath.Join(dir, "partners.json"), js, 0o644); err != nil {
		t.Fatal(err)
	}
	s := codestore.Open(dir, nil)
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Deployed("demo/partners", "c1"); e == nil {
		t.Fatal("index not loaded")
	}
	return s
}

func note(f finding.Finding) string {
	if f.Investigation == nil {
		return ""
	}
	return f.Investigation.Agent
}

// Every runtime finding no rule explains says why Tomosu Agent did not look,
// with the one thing to change.
func TestAgentSaysWhyItDidNotLook(t *testing.T) {
	r := unexplained("r1", "E06.pg-23505.runtime")
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"off", Config{AgentOff: "llm.runtime is off"}, "llm.runtime is off"},
		{"no source", Config{Investigate: func(context.Context, *codestore.Entry, string, finding.Finding) []finding.Finding { return nil }},
			"no source folder for demo/partners"},
		{"no index", Config{Sources: map[string]string{"demo/partners": "/src"}, Code: codestore.Open(t.TempDir(), nil),
			Investigate: func(context.Context, *codestore.Entry, string, finding.Finding) []finding.Finding { return nil }},
			"no code index for demo/partners"},
	}
	for _, tc := range cases {
		out := New(tc.cfg).agentCauses([]finding.Finding{r})
		if len(out) != 1 || !strings.Contains(note(out[0]), tc.want) {
			t.Errorf("%s: note = %q, want %q", tc.name, note(out[0]), tc.want)
		}
	}
	noLink := r
	noLink.Investigation = nil
	if out := New(Config{}).agentCauses([]finding.Finding{noLink}); !strings.Contains(note(out[0]), "does not point at code") {
		t.Errorf("unlinked: %q", note(out[0]))
	}
}

// Database and other error-code problems are investigated first, at most
// agentParallel at a time, and each answer replaces its finding.
func TestAgentQueueOrderAndAnswers(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	release := make(chan struct{})
	b := New(Config{Sources: map[string]string{"demo/partners": "/src"}, Code: indexed(t),
		Investigate: func(_ context.Context, _ *codestore.Entry, _ string, f finding.Finding) []finding.Finding {
			mu.Lock()
			asked = append(asked, f.CheckID)
			mu.Unlock()
			<-release
			if f.CheckID == "E06.pg-23505.runtime" {
				return []finding.Finding{agentFound("a1", f.CheckID, "13")}
			}
			return nil
		}})
	latency := unexplained("r1", "R02.extreme-tail")
	latency.Category = "R02"
	db := unexplained("r2", "E06.pg-23505.runtime")
	db.Category = "E06"
	logs := unexplained("r3", "R16.error-storm")
	logs.Category = "R16"
	out := b.agentCauses([]finding.Finding{latency, db, logs})
	for _, f := range out {
		if note(f) != "Queued for "+finding.Agent() {
			t.Errorf("%s: note = %q", f.ID, note(f))
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(asked)
		mu.Unlock()
		if n == agentParallel || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	got := append([]string(nil), asked...)
	mu.Unlock()
	if len(got) != agentParallel || got[0] != "E06.pg-23505.runtime" && got[1] != "E06.pg-23505.runtime" {
		t.Fatalf("asked %v: want the database error and the log storm first, %d at a time", got, agentParallel)
	}
	for _, id := range got {
		if id == "R02.extreme-tail" {
			t.Fatalf("latency asked before the error signals: %v", got)
		}
	}
	// While they run, the findings say so.
	for _, f := range b.agentCauses([]finding.Finding{db}) {
		if !strings.Contains(note(f), "is investigating") {
			t.Errorf("running note = %q", note(f))
		}
	}
	close(release)
	// Wait for both answers: the database signal's cause and the log storm's
	// "no cause"; they finish in either order.
	logsAnswered := func(fs []finding.Finding) bool {
		for _, f := range fs {
			if f.ID == "r3" {
				return strings.Contains(note(f), "named no cause")
			}
		}
		return false
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out = b.agentCauses([]finding.Finding{latency, db, logs})
		if containsID(out, "a1") && logsAnswered(out) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !containsID(out, "a1") {
		t.Fatalf("the agent's cause should replace the database finding: %+v", out)
	}
	for _, f := range out {
		if f.ID == "r3" && !strings.Contains(note(f), "named no cause") {
			t.Errorf("an answered signal with no cause says so: %q", note(f))
		}
	}
}

func containsID(fs []finding.Finding, id string) bool {
	for _, f := range fs {
		if f.ID == id {
			return true
		}
	}
	return false
}

// A rule finding a production signal was routed to with no drop-in fix gets a
// draft request with priority, and the verified draft is attached.
func TestRuntimeDraftsForCausesWithoutAFix(t *testing.T) {
	cause := finding.Finding{ID: "p1", CheckID: "E06.pg-40001-40P01.pre-merge", Category: "E06", Origin: finding.OriginBoth,
		Location:      finding.Location{Repo: "demo/partners", Commit: "c1", File: "app.py", StartLine: 20, Symbol: "save"},
		Fix:           &finding.Fix{Kind: finding.FixGuidance, Guidance: "retry the transaction"},
		Investigation: &finding.Investigation{Signals: []string{"E06.pg-40001-40P01.runtime"}}}
	withFix := cause
	withFix.ID, withFix.Fix = "p2", &finding.Fix{Kind: finding.FixTemplate, Patch: "--- a\n+++ b\n"}
	done := make(chan []string, 1)
	b := New(Config{Sources: map[string]string{"demo/partners": "/src"}, Code: indexed(t),
		Draft: func(_ context.Context, _ *codestore.Entry, root string, fs []finding.Finding) []finding.Finding {
			var ids []string
			out := append([]finding.Finding(nil), fs...)
			for i := range out {
				ids = append(ids, out[i].ID)
				out[i].Fix = &finding.Fix{Kind: finding.FixAIDraft, Patch: "--- a\n+++ b\n", Safety: []string{"parses"}}
			}
			done <- ids
			return out
		}})
	out := b.draftCauses([]finding.Finding{cause, withFix})
	if note(out[0]) != "Queued for "+finding.Agent()+" to draft a fix" {
		t.Errorf("note = %q", note(out[0]))
	}
	select {
	case ids := <-done:
		if strings.Join(ids, ",") != "p1" {
			t.Fatalf("drafted %v: only the cause with no drop-in fix", ids)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no draft requested")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out = b.draftCauses([]finding.Finding{cause, withFix})
		if out[0].Fix.Kind == finding.FixAIDraft {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if out[0].Fix.Kind != finding.FixAIDraft || finding.RouteOf(out[0]).Key != finding.RouteModelFix {
		t.Fatalf("the draft should be attached: %+v route %s", out[0].Fix, finding.RouteOf(out[0]).Key)
	}
	if out[1].Fix.Kind != finding.FixTemplate {
		t.Errorf("a rule fix is left alone")
	}
	// With drafting off the finding says why.
	off := New(Config{AgentOff: "llm.draft is off"}).draftCauses([]finding.Finding{cause})
	if !strings.Contains(note(off[0]), "did not draft a fix: llm.draft is off") {
		t.Errorf("off note = %q", note(off[0]))
	}
}
