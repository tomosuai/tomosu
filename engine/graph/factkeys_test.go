// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	logspb "go.opentelemetry.io/proto/slim/otlp/logs/v1"

	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

// observedFacts ingests one of every kind of signal and returns, per target,
// the fact keys the subjects carry.
func observedFacts(t *testing.T) map[string][]string {
	t.Helper()
	st, w, _ := setup(t)
	res := otlptest.Res{Service: "agent", Version: "v1", Env: "prod"}
	now := time.Now()
	t0 := now.Add(-time.Minute).Truncate(time.Minute).Add(5 * time.Second)
	tr := otlptest.ID(16)
	srv := server("/ask", 3*time.Second, 500, true)
	srv.TraceID, srv.SpanID, srv.Start = tr, otlptest.ID(8), t0
	add(t, w, telemetry.Traces, otlptest.Traces(res, srv,
		genaiCall(tr, srv.SpanID, t0, 400, ""),
		genaiCall(tr, srv.SpanID, t0.Add(300*time.Millisecond), 429, "")))
	add(t, w, telemetry.Logs, otlptest.Logs(res,
		otlptest.LogSpec{Time: now, Severity: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, Body: "agent run failed"}))
	app := &telemetry.Resource{Service: "agent", Instance: "agent-1"}
	var pts []telemetry.Point
	for i := 10; i >= 0; i-- {
		pts = append(pts, telemetry.Point{Res: app, Name: "process.memory.usage", Unit: "By", Kind: "gauge",
			Time: now.Add(-time.Duration(i) * time.Minute), Value: float64(1e8 + i)})
	}
	if err := w.Add(&telemetry.Batch{Points: pts}); err != nil {
		t.Fatal(err)
	}
	if err := w.FlushAll(); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, target := range []string{TargetEndpoint, TargetCall, TargetLog, TargetService, TargetMetric} {
		subs, err := st.Subjects(target, window(now))
		if err != nil {
			t.Fatal(err)
		}
		if len(subs) == 0 {
			t.Fatalf("no %s subjects", target)
		}
		seen := map[string]bool{}
		for _, s := range subs {
			for k := range s.Facts {
				seen[k] = true
			}
		}
		for k := range seen {
			out[target] = append(out[target], k)
		}
		sort.Strings(out[target])
	}
	return out
}

// TestRuntimeFactsAreDeclared keeps RuntimeFacts, the list rules are checked
// against, equal to what the graph really gives each target. A fact added to
// facts.go must be declared (so rules may use it); a declared fact the graph
// no longer gives fails here before a rule silently stops firing.
func TestRuntimeFactsAreDeclared(t *testing.T) {
	got := observedFacts(t)
	if os.Getenv("PRINT_RUNTIME_FACTS") != "" {
		for target, keys := range got {
			t.Logf("%s: %q", target, keys)
		}
	}
	for target, keys := range got {
		want := map[string]bool{}
		for _, k := range RuntimeFacts[target] {
			want[k] = true
		}
		have := map[string]bool{}
		for _, k := range keys {
			have[k] = true
			if !want[k] {
				t.Errorf("%s fact %q is given but not declared in RuntimeFacts", target, k)
			}
		}
		for k := range want {
			if !have[k] {
				t.Errorf("%s fact %q is declared in RuntimeFacts but not given", target, k)
			}
		}
	}
	if len(RuntimeCodeFacts) == 0 || !strings.Contains(strings.Join(RuntimeCodeFacts, ","), "service") {
		t.Errorf("runtime code facts: %v", RuntimeCodeFacts)
	}
}
