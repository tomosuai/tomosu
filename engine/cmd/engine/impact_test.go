// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/report"
)

func TestExplainCitesFindingsWithinBudget(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, string(b))
		fmt.Fprint(w, `{"choices":[{"message":{"content":"[{\"aspect\":\"reliability\",\"text\":\"Uploads are saved twice.\",\"findings\":[1]}]"}}]}`)
	}))
	defer srv.Close()
	m := &archmap.Map{Nodes: []archmap.Node{{ID: "r", Tier: archmap.TierRoutes, Label: "/upload"}, {ID: archmap.TestsNode, Tier: archmap.TierDelivery, Label: "Tests"}},
		Files: map[string]string{"a.py": "r", "t.py": archmap.TestsNode}}
	fs := []finding.Finding{
		{ID: "low", Title: "Weak test", Weight: 0.1, Location: finding.Location{File: "t.py"}},
		{ID: "high", Title: "Race", Weight: 0.95, Location: finding.Location{File: "a.py"}, Fix: &finding.Fix{Before: "secret_code()"}},
		{ID: "off", Title: "Elsewhere", Location: finding.Location{File: "other.py"}},
	}
	stage := func(calls int) *llmStage {
		cfg := &config.Config{}
		cfg.LLM.MaxBatchTokens = 6000
		return &llmStage{cfg: cfg, arch: m, errw: io.Discard, calls: calls, tokens: 100000, sum: &report.ModelSummary{},
			mc: models.Config{Provider: "openai-compatible", Model: "m", BaseURL: srv.URL}}
	}
	s := stage(1)
	s.explain(context.Background(), fs)
	if len(s.claims) != 1 || len(s.claims[0].Findings) != 1 || s.claims[0].Findings[0] != "high" {
		t.Fatalf("claims: %+v", s.claims)
	}
	if s.calls != 0 || s.sum.Requests != 1 || len(asked) != 1 {
		t.Fatalf("one request, counted: %d left, %d counted, %d made", s.calls, s.sum.Requests, len(asked))
	}
	if strings.Contains(asked[0], "secret_code") || strings.Contains(asked[0], "Elsewhere") || !strings.Contains(asked[0], "through releases") {
		t.Fatalf("sent: %s", asked[0])
	}
	s = stage(0)
	s.explain(context.Background(), fs)
	if len(asked) != 1 || s.claims != nil {
		t.Fatal("no request once the budget is spent")
	}
}
