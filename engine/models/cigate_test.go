// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func gateChanges() []GateChange {
	return []GateChange{
		{ID: "f1", Title: "Call without a timeout", Severity: "high", File: "app/pay.py", Language: "py",
			Diff: "--- a/app/pay.py\n+++ b/app/pay.py\n@@ -1,2 +1,2 @@\n-r = requests.get(u)\n+r = requests.get(u, timeout=5)\n"},
		{ID: "f2", Title: "Retry without backoff", Severity: "low", File: "app/jobs.py", Language: "py",
			Diff: "@@ -3 +3 @@\n-time.sleep(1)\n+time.sleep(backoff(n))\n"},
	}
}

// gateCloud is a fake Tomosu cloud: it records what the engine sent to the
// CI/CD endpoint and answers with reply.
type gateCloud struct {
	srv    *httptest.Server
	status int
	reply  string
	path   string
	auth   string
	raw    string
	body   gateBody
	hits   int
}

func newGateCloud(t *testing.T) *gateCloud {
	t.Helper()
	g := &gateCloud{status: http.StatusOK}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.hits++
		g.path, g.auth = r.URL.Path, r.Header.Get("Authorization")
		var raw strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			raw.Write(buf[:n])
			if err != nil {
				break
			}
		}
		g.raw = raw.String()
		_ = json.Unmarshal([]byte(g.raw), &g.body)
		if g.status != http.StatusOK {
			w.WriteHeader(g.status)
			return
		}
		_, _ = w.Write([]byte(g.reply))
	}))
	SetTomosuAccount(func() (string, string, error) { return g.srv.URL + "/api/v1/llm", "engine-token", nil })
	t.Cleanup(func() { g.srv.Close(); SetTomosuAccount(nil) })
	return g
}

func verdictJSON(ready bool, score int, issues string) string {
	r, _ := json.Marshal(ready)
	return `{"ready":` + string(r) + `,"ready_score":` + itoa(score) + `,"summary":"ok","issues":[` + issues + `]}`
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestCIGateSendsDataToTomosuCloudAndNoPrompt(t *testing.T) {
	g := newGateCloud(t)
	g.reply = verdictJSON(true, GateThreshold, "")
	// Whatever provider the person chose for model assist, the gate goes to
	// Tomosu cloud, and never to a configured endpoint.
	cfg := Config{Provider: Anthropic, Model: "claude-x", APIKey: "k", BaseURL: "https://elsewhere.invalid"}
	v, err := CIGate(context.Background(), cfg, GateInput{Custom: "No auth changes.", Changes: gateChanges()}, g.srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if g.hits != 1 || g.path != "/api/v1/llm/ci-gate" || g.auth != "Bearer engine-token" {
		t.Fatalf("hits %d, path %q, auth %q", g.hits, g.path, g.auth)
	}
	if !v.Passes() {
		t.Fatalf("verdict: %+v", v)
	}
	if strings.Contains(g.raw, `"model"`) {
		t.Fatalf("Tomosu cloud chooses the model, the engine sends none: %s", g.raw)
	}
	if g.body.Custom != "No auth changes." || len(g.body.Changes) != 2 {
		t.Fatalf("what was sent: %+v", g.body)
	}
	if c := g.body.Changes[0]; c.ID != "f1" || c.File != "app/pay.py" || !strings.Contains(c.Diff, "timeout=5") {
		t.Fatalf("the change: %+v", c)
	}
	// The prompt is Tomosu cloud's, never this program's.
	for _, banned := range []string{"merge gate", "Always check", "ready_score", "cannot be turned off", "criteria"} {
		if strings.Contains(g.raw, banned) {
			t.Errorf("the request must carry no prompt text, found %q in %s", banned, g.raw)
		}
	}
}

func TestCIGateWithoutACustomPromptSendsNone(t *testing.T) {
	g := newGateCloud(t)
	g.reply = verdictJSON(true, 88, "")
	if _, err := CIGate(context.Background(), Config{}, GateInput{Changes: gateChanges()}, g.srv.Client()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(g.raw, `"custom"`) {
		t.Fatalf("no custom prompt means no field: %s", g.raw)
	}
}

func TestCIGateRedactsSecretsInDiffsTitlesAndThePrompt(t *testing.T) {
	g := newGateCloud(t)
	g.reply = verdictJSON(true, 88, "")
	secret := "AKIAABCDEFGHIJKLMNOP"
	in := GateInput{Custom: "Never allow " + secret, Changes: []GateChange{{ID: "f1", Title: "key " + secret, File: "a.py",
		Diff: "+key = '" + secret + "'\n"}}}
	if _, err := CIGate(context.Background(), Config{}, in, g.srv.Client()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(g.raw, secret) {
		t.Fatalf("a credential left the engine: %s", g.raw)
	}
}

func TestCIGateCleansAndCapsThePersonsPrompt(t *testing.T) {
	g := newGateCloud(t)
	g.reply = verdictJSON(true, 88, "")
	long := "a\r\nb\x00c\x07" + strings.Repeat("x", maxCriteriaRunes+50)
	if _, err := CIGate(context.Background(), Config{}, GateInput{Custom: long, Changes: gateChanges()}, g.srv.Client()); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(g.body.Custom, "a\nbc") || len([]rune(g.body.Custom)) != maxCriteriaRunes {
		t.Fatalf("line breaks kept, control characters dropped, length capped: %q (%d)", g.body.Custom[:8], len([]rune(g.body.Custom)))
	}
}

func TestCIGateReadsTheVerdictAndTiesIssuesToTheirChange(t *testing.T) {
	g := newGateCloud(t)
	issue := `{"id":"f2","file":"app/jobs.py","line":3,"severity":"HIGH","category":"Security","problem":"the delay can be zero","recommendation":"keep a floor"}`
	invented := `{"id":"zzz","problem":"about a change that is not in the batch"}`
	empty := `{"id":"f1","problem":""}`
	g.reply = verdictJSON(false, 62, issue+","+invented+","+empty)
	v, err := CIGate(context.Background(), Config{}, GateInput{Changes: gateChanges()}, g.srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if v.Ready || v.Score != 62 || v.Passes() || len(v.Issues) != 1 {
		t.Fatalf("verdict: %+v", v)
	}
	if i := v.Issues[0]; i.ID != "f2" || i.Severity != "high" || i.Category != "security" || i.Line != 3 || i.Recommendation != "keep a floor" {
		t.Fatalf("issue: %+v", i)
	}
	g.reply = verdictJSON(true, 250, "")
	if v, _ = CIGate(context.Background(), Config{}, GateInput{Changes: gateChanges()}, g.srv.Client()); v.Score != 100 {
		t.Fatalf("score %d", v.Score)
	}
}

func TestGatePassMark(t *testing.T) {
	cases := []struct {
		ready bool
		score int
		pass  bool
	}{{true, GateThreshold, true}, {true, GateThreshold - 1, false}, {true, 100, true}, {false, 100, false}, {false, 10, false}, {true, 0, false}}
	for _, c := range cases {
		if got := (GateVerdict{Ready: c.ready, Score: c.score}).Passes(); got != c.pass {
			t.Errorf("ready=%v score=%d: passes=%v, want %v", c.ready, c.score, got, c.pass)
		}
	}
	if GateThreshold < 1 || GateThreshold > 100 {
		t.Fatalf("the pass mark is a percentage, got %d", GateThreshold)
	}
}

func TestCIGateFailureIsNeverAPass(t *testing.T) {
	g := newGateCloud(t)
	in := GateInput{Changes: gateChanges()}
	call := func() (GateVerdict, error) { return CIGate(context.Background(), Config{}, in, g.srv.Client()) }

	// An answer that is not a verdict: no score, no ready, not JSON.
	for _, bad := range []string{`{"ready": true}`, `{"ready_score": 90}`, `[]`, `all good`} {
		g.reply = bad
		if v, err := call(); err == nil || v.Passes() {
			t.Errorf("%q must be an error, got %+v %v", bad, v, err)
		}
	}
	g.reply = verdictJSON(true, 90, "")
	for status, check := range map[int]func(error) bool{
		http.StatusPaymentRequired:       func(e error) bool { return strings.Contains(e.Error(), "free model credit") },
		http.StatusUnauthorized:          func(e error) bool { return errors.Is(e, ErrNoTomosuAccount) },
		http.StatusForbidden:             func(e error) bool { return errors.Is(e, ErrNotPro) },
		http.StatusRequestEntityTooLarge: func(e error) bool { return errors.Is(e, ErrGateTooLarge) },
		http.StatusBadGateway:            func(e error) bool { return e != nil },
		http.StatusTooManyRequests:       func(e error) bool { return e != nil },
	} {
		g.status = status
		if _, err := call(); err == nil || !check(err) {
			t.Errorf("status %d: got %v", status, err)
		}
	}
}

func TestCIGateSignedOutSendsNothing(t *testing.T) {
	SetTomosuAccount(nil)
	if _, err := CIGate(context.Background(), Config{}, GateInput{Changes: gateChanges()}, nil); !errors.Is(err, ErrNoTomosuAccount) {
		t.Fatalf("want ErrNoTomosuAccount, got %v", err)
	}
}

func TestCIGateTooLargeSendsNothing(t *testing.T) {
	g := newGateCloud(t)
	g.reply = verdictJSON(true, 90, "")
	big := GateChange{ID: "f1", Title: "t", File: "a.py", Diff: strings.Repeat("+x = 1\n", 20000)}
	if _, err := CIGate(context.Background(), Config{}, GateInput{Changes: []GateChange{big}}, g.srv.Client()); !errors.Is(err, ErrGateTooLarge) {
		t.Fatalf("want ErrGateTooLarge, got %v", err)
	}
	if g.hits != 0 {
		t.Fatal("a batch that does not fit must not be split or sent")
	}
}

func TestCIGateWithNoChangesNeedsNoRequest(t *testing.T) {
	g := newGateCloud(t)
	v, err := CIGate(context.Background(), Config{}, GateInput{}, g.srv.Client())
	if err != nil || !v.Passes() || g.hits != 0 {
		t.Fatalf("%+v %v hits=%d", v, err, g.hits)
	}
}

const correctedDiff = "@@ -1,2 +1,2 @@\n-r = requests.get(u)\n+r = requests.get(u, timeout=5)\n"

func fixesJSON(issues, fixes string) string {
	return `{"ready":false,"ready_score":50,"summary":"no","issues":[` + issues + `],"fixes":[` + fixes + `]}`
}

func TestCIGateReadsCorrectedFixesForChangesWithIssues(t *testing.T) {
	g := newGateCloud(t)
	fix, _ := json.Marshal(map[string]string{"id": "f1", "file": "app/pay.py", "diff": correctedDiff})
	other, _ := json.Marshal(map[string]string{"id": "f2", "diff": correctedDiff}) // f2 has no issue
	unknown, _ := json.Marshal(map[string]string{"id": "zzz", "diff": correctedDiff})
	prose, _ := json.Marshal(map[string]string{"id": "f1", "diff": "just some words"})
	g.reply = fixesJSON(`{"id":"f1","problem":"p"}`, string(fix)+","+string(other)+","+string(unknown)+","+string(prose))
	v, err := CIGate(context.Background(), Config{}, GateInput{Changes: gateChanges()}, g.srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Fixes) != 1 || v.Fixes[0].ID != "f1" || v.Fixes[0].File != "app/pay.py" || !strings.Contains(v.Fixes[0].Diff, "timeout=5") || !strings.HasSuffix(v.Fixes[0].Diff, "\n") {
		t.Fatalf("only a diff for a change with an issue is kept: %+v", v.Fixes)
	}
}

func TestCIGateRestoresRedactedValuesAndDropsWhatItCannot(t *testing.T) {
	g := newGateCloud(t)
	secret := "AKIAABCDEFGHIJKLMNOP"
	in := GateInput{Changes: []GateChange{{ID: "f1", Title: "t", File: "a.py", Diff: "@@ -1 +1 @@\n-k = ''\n+k = '" + secret + "'\n"}}}
	// The model repeats the placeholder it was shown: the real value goes back in.
	restored, _ := json.Marshal(map[string]string{"id": "f1", "diff": "@@ -1 +1 @@\n-k = ''\n+k = '<redacted:1>'\n"})
	g.reply = fixesJSON(`{"id":"f1","problem":"p"}`, string(restored))
	v, err := CIGate(context.Background(), Config{}, in, g.srv.Client())
	if err != nil || len(v.Fixes) != 1 || !strings.Contains(v.Fixes[0].Diff, secret) || HasPlaceholder(v.Fixes[0].Diff) {
		t.Fatalf("the original value is restored: %+v %v", v.Fixes, err)
	}
	// A placeholder the engine never issued cannot be restored: the fix is dropped, never applied.
	invented, _ := json.Marshal(map[string]string{"id": "f1", "diff": "@@ -1 +1 @@\n-k = ''\n+k = '<redacted:9>'\n"})
	g.reply = fixesJSON(`{"id":"f1","problem":"p"}`, string(invented))
	v, err = CIGate(context.Background(), Config{}, in, g.srv.Client())
	if err != nil || len(v.Fixes) != 0 || len(v.Issues) != 1 {
		t.Fatalf("a fix with a placeholder is dropped and the issue stays: %+v %v", v, err)
	}
}

func TestCIGateMalformedFixesNeverBreakTheVerdict(t *testing.T) {
	g := newGateCloud(t)
	g.reply = `{"ready":false,"ready_score":40,"summary":"s","issues":[{"id":"f1","problem":"p"}],"fixes":"nope"}`
	v, err := CIGate(context.Background(), Config{}, GateInput{Changes: gateChanges()}, g.srv.Client())
	if err != nil || len(v.Issues) != 1 || len(v.Fixes) != 0 || v.Score != 40 {
		t.Fatalf("corrected diffs in the wrong shape cost only the diffs: %+v %v", v, err)
	}
}
