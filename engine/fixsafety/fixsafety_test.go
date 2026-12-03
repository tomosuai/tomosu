// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixsafety

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/outcome"
)

func tp(t time.Time) *time.Time { return &t }

// A fix's timeline becomes events by code, with the service's numbers
// before and after its deploy; nothing in the payload names the code,
// the repository, the service or the finding.
func TestBuildEventsByCode(t *testing.T) {
	now := time.Date(2026, 11, 24, 15, 30, 0, 0, time.UTC)
	dep := now.Add(-3 * time.Hour)
	tl := outcome.Timeline{FindingID: "f-secret-finding", CheckID: "01.external-call-timeouts", Repo: "acme/payments-private", File: "billing/charge.py",
		OpenedAt: now.Add(-30 * time.Hour), MergedAt: tp(now.Add(-26 * time.Hour)), PresentAt: tp(now.Add(-25 * time.Hour)),
		DeployedAt: tp(dep), Services: []string{"prod / payments-api"}, Stage: outcome.StageDeployed}
	var asked []string
	windows := func(svc string, from, to time.Time) ([]float64, []float64, []float64, time.Time, bool) {
		asked = append(asked, svc+" "+from.Format("15:04")+"-"+to.Format("15:04"))
		return []float64{10, 12}, []float64{0.1, 0.2}, []float64{80, 90}, from, true
	}
	rule := func(string) (string, int, string, string) {
		return "01.external-call-timeouts", 2, "template", "python"
	}
	c := Coder{Salt: []byte("install-secret-salt-0123456789")}
	es := Build([]outcome.Timeline{tl}, c, windows, rule, now)
	kinds := map[string]int{}
	for _, e := range es {
		kinds[e.Kind]++
		if e.Fix != c.Code("fix", "f-secret-finding") || e.EventID == "" {
			t.Errorf("event %+v", e)
		}
	}
	if kinds[KindOpened] != 1 || kinds[KindMerged] != 1 || kinds[KindPresent] != 1 || kinds[KindDeployed] != 1 || kinds[KindWindow] != 1 {
		t.Fatalf("kinds %v", kinds)
	}
	// Two hours before the deploy, and the last two whole hours since.
	if len(asked) != 2 || asked[0] != "prod / payments-api 10:30-12:30" || asked[1] != "prod / payments-api 13:00-15:00" {
		t.Errorf("windows asked %v", asked)
	}
	b, _ := json.Marshal(Payload{Install: "i_1", Events: es})
	for _, bad := range []string{"f-secret-finding", "acme", "payments", "charge.py", "billing", "prod /"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the payload names %q:\n%s", bad, b)
		}
	}
	// Built again a little later, the same facts keep their ids (a resend is
	// a duplicate) and a new hour adds one window.
	again := Build([]outcome.Timeline{tl}, c, windows, rule, now.Add(time.Hour))
	if again[0].EventID != es[0].EventID || len(again) != len(es) || again[len(again)-1].EventID == es[len(es)-1].EventID {
		t.Errorf("ids not stable or no new window")
	}
	// A reverted fix is no longer watched.
	tl.RevertedAt = tp(now.Add(-time.Hour))
	for _, e := range Build([]outcome.Timeline{tl}, c, windows, rule, now) {
		if e.Kind == KindWindow || e.Kind == KindDeployed {
			t.Errorf("reverted fix still watched: %s", e.Kind)
		}
	}
}

// The store keeps what was sent, the latest verdict per fix and what was
// acted on, across restarts.
func TestStoreRemembers(t *testing.T) {
	dir := t.TempDir()
	s := OpenStore(dir)
	es := []Event{{EventID: "e1", At: time.Now()}, {EventID: "e2", At: time.Now()}}
	s.MarkSent(es[:1], time.Now())
	v := Verdict{Fix: "f_1", At: time.Now(), Verdict: VerdictRegressed, Actions: []string{ActionAlert}}
	s.AddVerdicts(Verdicts{Cursor: "c1", Verdicts: []Verdict{v, {Fix: "f_1", At: v.At.Add(-time.Hour), Verdict: VerdictImproved}}})
	s.Acted(v, ActionAlert, true)
	s.SetEntitled(EntitledYes)

	r := OpenStore(dir)
	if u := r.Unsent(es); len(u) != 1 || u[0].EventID != "e2" {
		t.Errorf("unsent %v", u)
	}
	if got, ok := r.Verdict("f_1"); !ok || got.Verdict != VerdictRegressed || r.Cursor() != "c1" || r.Entitled() != EntitledYes {
		t.Errorf("verdict %+v cursor %q", got, r.Cursor())
	}
	if !r.Acted(v, ActionAlert, false) {
		t.Error("acted forgotten")
	}
	if !strings.HasPrefix(Words(v), "Regressed") {
		t.Error(Words(v))
	}
}

// Text from the cloud's verdict is cleaned before it is shown or sent on to
// Slack or e-mail: no mentions, markup or control characters, and short.
func TestWordsCleansCloudText(t *testing.T) {
	v := Verdict{Verdict: VerdictRegressed, Summary: map[string]string{"error_rate_change": "+40% <!channel> <@U123> @here\x1b[31m" + strings.Repeat("x", 200)}}
	w := Words(v)
	for _, bad := range []string{"<!channel>", "<@", "@here", "\x1b", "<", ">"} {
		if strings.Contains(w, bad) {
			t.Errorf("Words keeps %q: %q", bad, w)
		}
	}
	if len([]rune(w)) > 160 || !strings.Contains(w, "+40%") {
		t.Errorf("Words: %q", w)
	}
	if w := Words(Verdict{Verdict: "<!everyone> " + strings.Repeat("y", 500)}); strings.Contains(w, "<!") || len([]rune(w)) > 90 {
		t.Errorf("unknown verdict: %q", w)
	}
}
