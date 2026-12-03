// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"fmt"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
)

type stubAgent struct{}

func (stubAgent) Recent(n int) []agentmem.Entry {
	return []agentmem.Entry{
		{Kind: agentmem.KindFinding, At: time.Now(), FindingID: "f-abc", CheckID: "01.x", Verdict: "doubtful"},
		{Kind: agentmem.KindRun, At: time.Now(), Mode: "run", Run: &agentmem.RunCounts{Confirmed: 3, Requests: 2}},
	}
}

func (stubAgent) Digest(since time.Time) agentmem.Digest {
	return agentmem.Digest{Runs: 4, RunCounts: agentmem.RunCounts{Confirmed: 7, Requests: 9}}
}

func getPage(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	res, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func TestAgentPage(t *testing.T) {
	h, err := Handler(Config{Runtime: stubRuntime{}, Agent: stubAgent{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	page := getPage(t, h, "/agent")
	for _, want := range []string{"Recent agent work", "f-abc", "doubtful", `class="weekgrid"`, "<h3>Runs</h3><b>4</b><p>9 requests", "<b>7</b><p>confirmed"} {
		if !strings.Contains(page, want) {
			t.Errorf("agent page lacks %q", want)
		}
	}
	if api := getPage(t, h, "/api/agent"); !strings.Contains(api, `"Recent"`) {
		t.Errorf("api: %s", api)
	}
	off, _ := Handler(Config{Runtime: stubRuntime{}, Token: testToken})
	if page := getPage(t, off, "/agent"); !strings.Contains(page, brand.DisplayName+" Agent is off") {
		t.Errorf("off page: %s", page)
	}
}

// A busy week of model assist is thousands of entries, so the page shows
// them a screen at a time instead of one wall or an arbitrary first 30.
type manyAgent struct{ n int }

func (m manyAgent) Recent(n int) []agentmem.Entry {
	out := make([]agentmem.Entry, 0, m.n)
	for i := 0; i < m.n && i < n; i++ {
		out = append(out, agentmem.Entry{Kind: agentmem.KindFinding, At: time.Now(),
			FindingID: fmt.Sprintf("f-%03d", i), CheckID: "01.x", Verdict: "confirmed"})
	}
	return out
}

func (manyAgent) Digest(since time.Time) agentmem.Digest { return agentmem.Digest{Runs: 1} }

func TestAgentPagePaginatesRecentWork(t *testing.T) {
	h, err := Handler(Config{Runtime: stubRuntime{}, Agent: manyAgent{n: 60}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	first := getPage(t, h, "/agent")
	if !strings.Contains(first, "f-000") {
		t.Error("the first page must start at the newest entry")
	}
	if strings.Contains(first, "f-030") {
		t.Error("the first page must not hold every entry")
	}
	if !strings.Contains(first, "1–25 of 60") {
		t.Errorf("the page must say where it is in the list:\n%s", first)
	}
	third := getPage(t, h, "/agent?page=3")
	if !strings.Contains(third, "f-055") || strings.Contains(third, "f-000") {
		t.Error("page 3 must hold the last entries and not the first")
	}
	if !strings.Contains(third, "51–60 of 60") {
		t.Error("the last page must say so")
	}
}
