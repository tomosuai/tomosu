package ui

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/models"
)

// firstRepo is the repository of the first open finding.
func firstRepo(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	var out struct {
		Findings []struct {
			Location struct {
				Repo string `json:"repo"`
			} `json:"location"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(get(t, srv.URL+"/api/findings")), &out); err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Findings {
		if f.Location.Repo != "" {
			return f.Location.Repo
		}
	}
	t.Fatal("no finding with a repository")
	return ""
}

type planJSON struct {
	Plan    string `json:"plan"`
	Summary struct {
		Accept, Reject, Leave int
	} `json:"summary"`
	Decisions []struct {
		FindingID string `json:"finding_id"`
		Action    string `json:"action"`
		By        string `json:"by"`
		Reason    string `json:"reason"`
		Overruled string `json:"overruled"`
	} `json:"decisions"`
	Agent     string `json:"agent"`
	AgentNote string `json:"agent_note"`
}

func startPlan(t *testing.T, srv *httptest.Server, repo, token string) (*http.Response, planJSON) {
	t.Helper()
	resp, err := http.PostForm(srv.URL+"/api/findings/autofix", url.Values{"repo": {repo}, "token": {token}})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var pl planJSON
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &pl)
	return resp, pl
}

func TestAutoFixPlansThenAppliesOnlyOnClick(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	before := get(t, srv.URL+"/api/findings?view=accepted")

	if resp, _ := startPlan(t, srv, repo, "wrong-token-000000000"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Auto Fix needs the right to make changes: %s", resp.Status)
	}
	resp, pl := startPlan(t, srv, repo, testToken)
	if resp.StatusCode != http.StatusOK || pl.Plan == "" || len(pl.Decisions) == 0 {
		t.Fatalf("plan: %s %+v", resp.Status, pl)
	}
	if pl.Summary.Accept+pl.Summary.Reject+pl.Summary.Leave != len(pl.Decisions) {
		t.Fatalf("summary does not add up: %+v", pl.Summary)
	}
	if !strings.Contains(pl.AgentNote, "confidence scores alone") {
		t.Fatalf("without a model the plan says it comes from the scores: %q", pl.AgentNote)
	}
	// Making a plan changes nothing.
	if after := get(t, srv.URL+"/api/findings?view=accepted"); after != before {
		t.Fatal("a plan must not accept anything by itself")
	}
	page := get(t, srv.URL+"/findings/autofix/"+pl.Plan)
	for _, want := range []string{"Auto Fix plan", "Apply plan", "Guardrails"} {
		if !strings.Contains(page, want) {
			t.Errorf("plan page lacks %q", want)
		}
	}

	form := url.Values{"token": {testToken}}
	wantAcc := 0
	for _, d := range pl.Decisions {
		if d.Action != "leave" {
			form.Add("pick", d.FindingID)
		}
		if d.Action == "accept" {
			wantAcc++
		}
	}
	r2, err := http.PostForm(srv.URL+"/api/findings/autofix/"+pl.Plan+"/apply", form)
	if err != nil {
		t.Fatal(err)
	}
	var res struct{ Accepted, Rejected int }
	_ = json.NewDecoder(r2.Body).Decode(&res)
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK || res.Accepted != wantAcc {
		t.Fatalf("apply: %s %+v, want %d accepted", r2.Status, res, wantAcc)
	}
	if wantAcc > 0 && !strings.Contains(get(t, srv.URL+"/api/findings?view=accepted"), "agent") {
		t.Error("decisions applied from a plan are recorded as the agent's")
	}
	r3, _ := http.PostForm(srv.URL+"/api/findings/autofix/"+pl.Plan+"/apply", form)
	if r3.StatusCode != http.StatusConflict {
		t.Fatalf("a plan applies once: %s", r3.Status)
	}
}

func TestAutoFixAgentStaysInsideTheGuardrails(t *testing.T) {
	// A model that wants to accept everything.
	var asked int
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		var body struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := strings.Count(body.Messages[len(body.Messages)-1].Content, "### FINDING ")
		var items []string
		for i := 1; i <= n; i++ {
			items = append(items, fmt.Sprintf(`{"finding":%d,"decision":"accept","reason":"agent says yes"}`, i))
		}
		reply, _ := json.Marshal("[" + strings.Join(items, ",") + "]")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%s}}]}`, reply)
	}))
	defer fake.Close()
	b, _, _ := booktest.Setup(t, "../..", true)
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, AutoFixModel: func() (models.Config, bool) {
		return models.Config{Provider: models.OpenAICompatible, Model: "test", BaseURL: fake.URL}, true
	}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	_, pl := startPlan(t, srv, firstRepo(t, srv), testToken)
	if asked == 0 || pl.Agent == "" {
		t.Fatalf("the agent reviews the plan: asked %d, %+v", asked, pl)
	}
	for _, d := range pl.Decisions {
		if d.Action == "accept" && d.By != "agent" {
			t.Errorf("%s accepted but not by the agent: %+v", d.FindingID, d)
		}
		if d.Action != "accept" && d.Overruled == "" && d.By == "agent" {
			t.Errorf("%s: the agent asked to accept; a different outcome must say which guardrail stopped it: %+v", d.FindingID, d)
		}
	}
}

func TestFindingsResetFiltersAndConfidence(t *testing.T) {
	srv, _ := recsServer(t)
	plain := get(t, srv.URL+"/findings")
	if strings.Contains(plain, "Reset filters") {
		t.Error("no Reset filters link while nothing is filtered")
	}
	if !strings.Contains(plain, `class="confpill`) {
		t.Error("open findings show a confidence score")
	}
	if !strings.Contains(plain, "Auto Fix") || !strings.Contains(plain, "Choose a repository first") {
		t.Error("Auto Fix is offered, and asks for a repository when none is chosen")
	}
	filtered := get(t, srv.URL+"/findings?sev=high")
	if !strings.Contains(filtered, `class="resetf" href="/findings?view=open"`) {
		t.Error("a filtered page offers Reset filters back to the same tab")
	}
}

func TestFindingWhyCards(t *testing.T) {
	srv, _ := recsServer(t)
	id := findingID(t, srv, "01.retry-backoff", "checkout")
	page := get(t, srv.URL+"/findings/"+id)
	for _, want := range []string{`class="whygrid"`, "What matched", "Seen in production", "Why it matters", "The fix", "Confidence", "Track record", "Full reasoning trail"} {
		if !strings.Contains(page, want) {
			t.Errorf("finding page lacks %q", want)
		}
	}
}

// svcRuntime sees one service whose findings carry no service name in the
// test data, so its key matches them.
type svcRuntime struct{ stubRuntime }

func (svcRuntime) Service(id int64) (*graph.ServiceDetail, error) {
	if id != 9 {
		return nil, sql.ErrNoRows
	}
	return &graph.ServiceDetail{Summary: graph.ServiceSummary{ID: 9}}, nil
}

func TestAutoFixOnAServicesWhatToFix(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	h, err := Handler(Config{Recs: b, Runtime: svcRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	page := get(t, srv.URL+"/services/9")
	if !strings.Contains(page, `name="service" value="9"`) || !strings.Contains(page, "Auto Fix") {
		t.Fatal("What to fix offers Auto Fix for the service")
	}
	resp, err := http.PostForm(srv.URL+"/api/findings/autofix", url.Values{"service": {"9"}, "token": {testToken}})
	if err != nil {
		t.Fatal(err)
	}
	var pl struct {
		Plan      string   `json:"plan"`
		Repos     []string `json:"repos"`
		Decisions []struct {
			FindingID string `json:"finding_id"`
			Action    string `json:"action"`
		} `json:"decisions"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&pl)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(pl.Decisions) == 0 || len(pl.Repos) != 1 || pl.Repos[0] != "demo/shop" {
		t.Fatalf("service plan: %s %+v", resp.Status, pl)
	}
	plan := get(t, srv.URL+"/findings/autofix/"+pl.Plan)
	if !strings.Contains(plan, `href="/services/9#fix"`) || !strings.Contains(plan, "on the service") {
		t.Fatal("the plan names the service and links back to its What to fix")
	}
	// Apply from the page returns to the service, with the banner.
	form := url.Values{"token": {testToken}, "format": {"html"}}
	for _, d := range pl.Decisions {
		if d.Action != "leave" {
			form.Add("pick", d.FindingID)
		}
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r2, err := noFollow.PostForm(srv.URL+"/api/findings/autofix/"+pl.Plan+"/apply", form)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	loc := r2.Header.Get("Location")
	if !strings.HasPrefix(loc, "/services/9?") || !strings.HasSuffix(loc, "#fix") || !strings.Contains(loc, "done=autofix") {
		t.Fatalf("apply returns to the service: %q", loc)
	}
	if !strings.Contains(get(t, srv.URL+strings.TrimSuffix(loc, "#fix")), "Auto Fix applied") {
		t.Fatal("the service page shows what Auto Fix did")
	}
}
