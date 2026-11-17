package pri

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

func check(id, cat string, w float64) *rules.Check {
	return &rules.Check{ID: id, Category: cat, Kind: rules.KindPreMerge, Status: rules.StatusActive, Weight: w, Detect: &rules.Detect{}}
}

var checks = []*rules.Check{
	check("01.timeout", "01", 0.9), check("01.retry", "01", 0.7),
	check("02.logs", "02", 0.5),
	check("11.rate", "11", 0.6), check("13.nplus1", "13", 0.8),
}

func fnd(id, file string, w float64) finding.Finding {
	return finding.Finding{ID: id + file, CheckID: id, Weight: w, Origin: finding.OriginPreMerge, Location: finding.Location{Repo: "acme/payments", File: file}}
}

func TestHandleIsOpaqueAndPerInstall(t *testing.T) {
	a := Handle([]byte("salt-one"), KindRepo, "acme/payments")
	if a != Handle([]byte("salt-one"), KindRepo, "acme/payments") {
		t.Fatal("handle is not stable")
	}
	if a == Handle([]byte("salt-two"), KindRepo, "acme/payments") {
		t.Error("two installs must give the same name two handles")
	}
	if a == Handle([]byte("salt-one"), KindService, "acme/payments") {
		t.Error("kind must be part of the handle")
	}
	if len(a) != 32 || strings.ContainsAny(a, "/ ") || strings.Contains(a, "acme") {
		t.Errorf("handle %q is not opaque hex", a)
	}
}

func catByName(d *Dev, name string) *Category {
	for i := range d.Categories {
		if d.Categories[i].Name == name {
			return &d.Categories[i]
		}
	}
	return nil
}

func TestNothingToCollectMeansNoFacts(t *testing.T) {
	// Not scanned and no findings: nothing is claimed.
	if m := Collect(Input{Kind: KindRepo, Name: "r", Checks: checks}); m.Facts.Dev != nil {
		t.Errorf("%+v", m.Facts)
	}
	// No rules at all: there is nothing to report either.
	if m := Collect(Input{Kind: KindRepo, Name: "r", Scanned: true}); m.Facts.Dev != nil {
		t.Error("facts without any rule")
	}
}

func TestCleanScannedRepoReportsEveryRuleAsPassed(t *testing.T) {
	m := Collect(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 40})
	d := m.Facts.Dev
	if d == nil || d.FilesTotal != 40 || len(d.RecFiles) != 0 {
		t.Fatalf("%+v", d)
	}
	// The five shared categories carry the names the plugin's scans use.
	for _, n := range []string{"Stability (Shield)", "Observability (Eyes)", "Traffic Management", "Database Performance"} {
		c := catByName(d, n)
		if c == nil || c.Passed != c.Total || c.Total == 0 {
			t.Errorf("%s: %+v", n, c)
		}
	}
	if s := catByName(d, "Stability (Shield)"); s.Total != 1.6 || len(s.Rules) != 2 {
		t.Errorf("stability %+v", s)
	}
	if m.Facts.Prod != nil || m.Facts.Logs != nil {
		t.Error("no production data: nothing about production may be reported")
	}
}

func TestFindingsFailRulesOncePerCheckAndCountAsRecommendations(t *testing.T) {
	m := Collect(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 10, Findings: []finding.Finding{
		fnd("01.timeout", "a.py", 0.9), fnd("01.timeout", "b.py", 0.9), // same check twice: one failed rule
		fnd("13.nplus1", "c.py", 0.8)}})
	d := m.Facts.Dev
	s := catByName(d, "Stability (Shield)")
	if s.Passed != 0.7 || s.Total != 1.6 {
		t.Errorf("stability %+v", s)
	}
	if len(d.RecFiles) != 3 || len(m.RecNames) != 3 {
		t.Errorf("every open finding is a recommendation: %v %v", d.RecFiles, m.RecNames)
	}
	failed := 0
	for _, c := range d.Categories {
		for _, r := range c.Rules {
			if !r.Passed {
				failed++
			}
		}
	}
	if failed != 2 {
		t.Errorf("failed rules %d", failed)
	}
}

func TestModelFindingsAreSentTogetherWithRuleFindings(t *testing.T) {
	ai := fnd("ai.cache-stampede", "a.py", 0.8)
	ai.Category = "24"
	aiNoCat := fnd("ai.other", "b.py", 0.5)
	unknown := fnd("99.not-a-check", "a.py", 0.9)
	m := Collect(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 10,
		CategoryName: func(id string) string { return map[string]string{"24": "Caching Resilience"}[id] },
		Findings:     []finding.Finding{fnd("01.timeout", "c.py", 0.9), ai, aiNoCat, unknown}})
	d := m.Facts.Dev
	// one rule finding + two model findings; the unknown check is not a rule of the matrix
	if len(d.RecFiles) != 3 {
		t.Errorf("recommendations %d", len(d.RecFiles))
	}
	c := catByName(d, "Caching Resilience")
	if c == nil || len(c.Rules) != 1 || c.Rules[0].Source != SourceLLM || c.Rules[0].Passed || c.Total != 0.8 || c.Passed != 0 {
		t.Errorf("model finding as a failed rule: %+v", c)
	}
	if r := c.Rules[0]; strings.Contains(r.ID, "stampede") {
		t.Errorf("the model finding's id must not be sent: %q", r.ID)
	}
	if s := catByName(d, "Stability (Shield)"); s.Rules[1].Source != SourceRule {
		t.Errorf("%+v", s.Rules)
	}
}

func TestRuntimeAddsProductionFactsOnlyWithData(t *testing.T) {
	sig := func(id string, w float64) *rules.Check {
		return &rules.Check{ID: id, Category: "R11", Kind: rules.KindRuntime, Status: rules.StatusActive, Weight: w, Detect: &rules.Detect{}}
	}
	cs := []*rules.Check{check("01.timeout", "01", 0.9), check("01.retry", "01", 0.7), check("02.logs", "02", 0.5)}
	cs[0].PairsWith = []string{"R11.dep-errors"}
	cs[1].PairsWith = []string{"R11.timeouts", "R11.dep-errors"}
	signals := []*rules.Check{sig("R11.dep-errors", 0.8), sig("R11.timeouts", 0.6)}
	code := Input{Kind: KindService, Name: "prod / shop", Scanned: true, Checks: cs, Signals: signals, Files: 10}

	noReq := code
	noReq.Runtime = &Runtime{}
	if m := Collect(noReq); m.Facts.Prod != nil || m.Facts.Logs != nil {
		t.Error("no request and no signal: no production facts")
	}

	live := code
	live.Runtime = &Runtime{Requests: 1000, P95Ms: 640.4, LogInfo: 90, LogWarn: 6, LogError: 4, LogTemplates: 3, LogsWithTrace: 0.25,
		Firing: map[string]bool{"R11.timeouts": true}}
	m := Collect(live)
	p, l := m.Facts.Prod, m.Facts.Logs
	if p == nil || p.P95Ms != 640 || l == nil || l.Info != 90 || l.Warn != 6 || l.Error != 4 || l.MissingTracePct == nil || *l.MissingTracePct != 75 {
		t.Fatalf("prod %+v logs %+v", p, l)
	}
	// Both signals belong to category 01 (the lowest category of the checks naming them); the firing one failed.
	st := catByName(&Dev{Categories: p.Categories}, "Stability (Shield)")
	if st == nil || st.Total != 1.4 || st.Passed != 0.8 || len(st.Rules) != 2 {
		t.Errorf("prod stability %+v", st)
	}
	// Observability has no paired signal: production repeats its pre-merge result, which adds no drift.
	ob, dev := catByName(&Dev{Categories: p.Categories}, "Observability (Eyes)"), catByName(m.Facts.Dev, "Observability (Eyes)")
	if ob == nil || len(ob.Rules) != 0 || ob.Passed != dev.Passed || ob.Total != dev.Total {
		t.Errorf("prod observability %+v vs %+v", ob, dev)
	}

	// A service with no logs reports none: nothing is invented from the traces.
	quiet := code
	quiet.Runtime = &Runtime{Requests: 10}
	if m := Collect(quiet); m.Facts.Logs != nil {
		t.Error("logs reported for a service without log lines")
	}
	// A service not linked to code reports production only.
	unlinked := Input{Kind: KindService, Name: "s", Checks: cs, Signals: signals, Runtime: &Runtime{Requests: 5, P95Ms: 10, LogInfo: 5}}
	if m := Collect(unlinked); m.Facts.Dev != nil || m.Facts.Prod == nil || len(m.Facts.Prod.Categories) != 0 {
		t.Errorf("%+v", m.Facts)
	}
}

func TestPayloadCarriesNoNames(t *testing.T) {
	salt := []byte("install-salt")
	ms := []Measurement{
		Collect(Input{Kind: KindRepo, Name: "acme/payments-secret-name", Scanned: true, Checks: checks, Files: 10,
			Findings: []finding.Finding{fnd("01.timeout", "src/payments/checkout.py", 0.9)}}),
		Collect(Input{Kind: KindRepo, Name: "empty", Checks: checks}), // nothing to report
	}
	targets := BuildPayload(salt, ms)
	if len(targets) != 1 {
		t.Fatalf("targets without facts must not be sent: %d", len(targets))
	}
	b, _ := json.Marshal(Payload{PayloadVersion: PayloadVersion, EngineVersion: "1.0.0", RulesVersion: "v1", MeasuredAt: "2026-11-16T00:00:00Z", Targets: targets})
	for _, forbidden := range []string{"acme", "payments", "checkout.py", "src/", "empty", "secret", "01.timeout"} {
		if strings.Contains(string(b), forbidden) {
			t.Errorf("payload leaks %q: %s", forbidden, b)
		}
	}
	if !strings.Contains(string(b), Handle(salt, KindRepo, "acme/payments-secret-name")) {
		t.Errorf("payload lacks the handle: %s", b)
	}
	for _, c := range targets[0].Dev.Categories {
		for _, r := range c.Rules {
			if strings.Contains(r.ID, ".") {
				t.Errorf("rule ids must be ordinals, got %q", r.ID)
			}
		}
	}
	if rf := targets[0].Dev.RecFiles; len(rf) != 1 || rf[0] != Handle(salt, "file", "acme/payments\x00src/payments/checkout.py") {
		t.Errorf("recommendation files must be handles: %v", rf)
	}
}
