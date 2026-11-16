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

func TestNothingToMeasureMeansNoIndices(t *testing.T) {
	// Not scanned and no findings: nothing is claimed.
	m := Measure(Input{Kind: KindRepo, Name: "r", Checks: checks})
	if m.Active() != 0 {
		t.Errorf("%v", m.Indices)
	}
	// No rules at all: the code indices cannot be computed either.
	if Measure(Input{Kind: KindRepo, Name: "r", Scanned: true}).Active() != 0 {
		t.Error("indices without any rule")
	}
}

func TestCleanScannedRepoScoresHighButNotPerfect(t *testing.T) {
	m := Measure(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 40})
	fi, gc, cv := m.Indices[FI], m.Indices[GC], m.Indices[CV]
	if !fi.HasData || !gc.HasData || !cv.HasData || m.Active() != 3 {
		t.Fatalf("code scan alone should give FI, GC and CV: %v", m.Indices)
	}
	// Test coverage is unknown to the engine and counts as neutral, as in the normal PRI.
	if fi.Value != 92.5 || gc.Value != 100 || cv.Value != 100 {
		t.Errorf("fi=%v gc=%v cv=%v", fi.Value, gc.Value, cv.Value)
	}
	if _, ok := m.Indices[RS]; ok {
		t.Error("no production data: RS must be left out, not guessed")
	}
}

func TestFindingsLowerTheCodeIndices(t *testing.T) {
	clean := Measure(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 10})
	bad := Measure(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 10, Findings: []finding.Finding{
		fnd("01.timeout", "a.py", 0.9), fnd("01.timeout", "b.py", 0.9), // same check twice counts once
		fnd("13.nplus1", "c.py", 0.8), fnd("02.logs", "a.py", 0.5),
	}})
	for _, k := range []string{FI, GC, CV} {
		if !(bad.Indices[k].Value < clean.Indices[k].Value) {
			t.Errorf("%s did not drop: clean %v bad %v", k, clean.Indices[k], bad.Indices[k])
		}
	}
	once := Measure(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 10, Findings: []finding.Finding{fnd("01.timeout", "a.py", 0.9)}})
	twice := Measure(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 10, Findings: []finding.Finding{fnd("01.timeout", "a.py", 0.9), fnd("01.timeout", "a.py", 0.9)}})
	if once.Indices[GC] != twice.Indices[GC] || once.Indices[FI] != twice.Indices[FI] {
		t.Error("a check that fails at two sites must count once for FI and GC")
	}
}

func TestModelSuggestionsAndUnknownChecksAreIgnored(t *testing.T) {
	ai := fnd("ai.stability", "a.py", 0.9)
	unknown := fnd("99.not-a-check", "a.py", 0.9)
	base := Measure(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 10})
	got := Measure(Input{Kind: KindRepo, Name: "r", Scanned: true, Checks: checks, Files: 10, Findings: []finding.Finding{ai, unknown}})
	if got.Indices[FI] != base.Indices[FI] || got.Indices[GC] != base.Indices[GC] {
		t.Errorf("an AI suggestion or an unknown check changed the score: %v vs %v", got.Indices, base.Indices)
	}
}

func TestRuntimeAddsIndicesOnlyWithData(t *testing.T) {
	code := Input{Kind: KindService, Name: "prod / shop", Scanned: true, Checks: checks, Files: 10}
	noReq := code
	noReq.Runtime = &Runtime{Requests: 0, SignalsTotal: 4}
	if m := Measure(noReq); m.Indices[RS].HasData {
		t.Error("RS without any request must not have data")
	}

	live := code
	live.Runtime = &Runtime{Requests: 1000, ErrorRate: 0.1, P95Ms: 1000, LogsWithTrace: 0.5, SignalsTotal: 4, SignalsFiring: 2}
	m := Measure(live)
	// RS = 1 − (0.4·0.1 + 0.1·1) = 0.86
	if rs := m.Indices[RS]; !rs.HasData || rs.Value != 86 || rs.N != 1000 {
		t.Errorf("rs %+v", rs)
	}
	// Production passes less (2 of 4 signals firing) than pre-merge (all checks pass): drift 0.5.
	if di := m.Indices[DI]; !di.HasData || di.Value != 50 {
		t.Errorf("di %+v", di)
	}
	if base := Measure(code); !(m.Indices[FI].Value < base.Indices[FI].Value) {
		t.Error("production errors must lower FI")
	}
}

func TestPayloadCarriesNumbersOnly(t *testing.T) {
	salt := []byte("install-salt")
	ms := []Measurement{
		Measure(Input{Kind: KindRepo, Name: "acme/payments-secret-name", Scanned: true, Checks: checks, Files: 10,
			Findings: []finding.Finding{fnd("01.timeout", "src/payments/checkout.py", 0.9)}}),
		Measure(Input{Kind: KindRepo, Name: "empty", Checks: checks}), // nothing to measure
	}
	targets := BuildPayload(salt, ms)
	if len(targets) != 1 {
		t.Fatalf("targets without data must not be sent: %d", len(targets))
	}
	b, _ := json.Marshal(Payload{EngineVersion: "1.0.0", RulesVersion: "v1", MeasuredAt: "2026-11-16T00:00:00Z", Targets: targets})
	for _, forbidden := range []string{"acme", "payments", "checkout.py", "src/", "01.timeout", "empty"} {
		if strings.Contains(string(b), forbidden) {
			t.Errorf("payload leaks %q: %s", forbidden, b)
		}
	}
	if !strings.Contains(string(b), Handle(salt, KindRepo, "acme/payments-secret-name")) {
		t.Errorf("payload lacks the handle: %s", b)
	}
}
