package ui

import (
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
	for _, want := range []string{"Recent agent work", "f-abc", "doubtful", "4 run(s), 9 request(s)", "7 confirmed"} {
		if !strings.Contains(page, want) {
			t.Errorf("agent page lacks %q", want)
		}
	}
	if api := getPage(t, h, "/api/agent"); !strings.Contains(api, `"Recent"`) {
		t.Errorf("api: %s", api)
	}
	off, _ := Handler(Config{Runtime: stubRuntime{}, Token: testToken})
	if page := getPage(t, off, "/agent"); !strings.Contains(page, "Model assist is off") {
		t.Errorf("off page: %s", page)
	}
}
