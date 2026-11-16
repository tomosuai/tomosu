// Package pri measures a repository or a service for the Production
// Reliability Index (CLAUDE.md §7).
//
// The engine only measures. It turns findings, the rules that were checked
// and (when OpenTelemetry data exists) what a service did in production
// into one 0-100 value per index, with a flag saying whether the index had
// anything to measure. Weights, the way the indices are combined, bands and
// trends are the cloud's: they never appear in this open-source tree.
//
// The formulas follow the Production Reliability Index used everywhere else
// in Tomosu (FI, GC, CV, DI, RS), adapted to what the engine knows. An index
// with no data is left out and the cloud renormalises over the rest, so
// someone with only code scans still gets a score.
//
// What leaves the engine is a Payload: numbers keyed by an opaque handle.
// Names of repositories, services and files never leave (CLAUDE.md §9);
// the handle-to-name map stays on this machine.
package pri

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sort"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Index keys, the same codes the cloud scores.
const (
	FI = "fi" // fragility: stability, observability, dependency resilience and overall pass rate
	GC = "gc" // guardrail compliance: severity-weighted share of checks that fail
	CV = "cv" // code volatility: how widely findings are spread over the code
	DI = "di" // drift: production is passing less than pre-merge
	RS = "rs" // runtime signals: error rate and latency in production
)

// Target kinds.
const (
	KindRepo    = "repo"
	KindService = "service"
)

// Category ids of the pre-merge matrix (rules/v1/premerge-checks.yaml) that
// the fragility index looks at.
const (
	catStability     = "01"
	catObservability = "02"
)

var catDependency = map[string]bool{"11": true, "12": true, "13": true}

// Runtime is what a service did in production.
type Runtime struct {
	Requests  int64
	ErrorRate float64 // 0..1
	P95Ms     float64
	// LogsWithTrace is the share of log lines carrying a trace id, 0..1.
	LogsWithTrace float64
	// SignalsTotal is how many runtime signals were evaluated and
	// SignalsFiring how many are active.
	SignalsTotal, SignalsFiring int
}

// Input is everything needed to measure one target.
type Input struct {
	Kind string // KindRepo or KindService
	Name string // stays on this machine
	// Scanned says the code was checked (an index or scan exists), so the
	// code indices can speak even when no finding is open.
	Scanned bool
	// Findings are the open findings of this target.
	Findings []finding.Finding
	// Checks are the rules this target was checked against; only scored
	// pre-merge checks count.
	Checks []*rules.Check
	// Files is how many files were checked (0 when unknown).
	Files int
	// Runtime is nil when the target has no production data.
	Runtime *Runtime
}

// Value is one index of one target.
type Value struct {
	Value   float64 `json:"value"`    // 0..100
	HasData bool    `json:"has_data"` // false: left out of the score
	N       int     `json:"n"`        // size of the sample behind it
}

// Measurement is the result for one target.
type Measurement struct {
	Kind    string
	Name    string
	Indices map[string]Value
}

// Active returns the number of indices that have data.
func (m Measurement) Active() int {
	n := 0
	for _, v := range m.Indices {
		if v.HasData {
			n++
		}
	}
	return n
}

// Handle is the opaque id the cloud knows a target by. It is an HMAC keyed by
// a random salt that never leaves this install, so the cloud cannot recover or
// match names, and the same name on two installs gets two handles.
func Handle(salt []byte, kind, name string) string {
	h := hmac.New(sha256.New, salt)
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(name))
	return hex.EncodeToString(h.Sum(nil))[:32]
}

func clamp01(v float64) float64 { return math.Min(1, math.Max(0, v)) }

// score100 turns a 0..1 value into 0..100 with one decimal.
func score100(v float64) float64 { return math.Round(clamp01(v)*1000) / 10 }

// severityWeight is how much one failing check counts, by severity.
func severityWeight(f finding.Finding) float64 {
	sev := f.Severity
	if sev == "" {
		sev = finding.SeverityOf(f)
	}
	switch sev {
	case finding.SeverityCritical:
		return 1.0
	case finding.SeverityHigh:
		return 0.6
	}
	return 0.2
}

// Measure computes the indices of one target.
func Measure(in Input) Measurement {
	m := Measurement{Kind: in.Kind, Name: in.Name, Indices: map[string]Value{}}

	// Scored pre-merge checks, by id and category.
	catOf := map[string]string{}
	totalByCat := map[string]int{}
	var maxRisk float64
	for _, c := range in.Checks {
		if c == nil || c.Kind != rules.KindPreMerge || !c.Scored() {
			continue
		}
		catOf[c.ID] = c.Category
		totalByCat[c.Category]++
		maxRisk += math.Max(c.Weight, 0)
	}
	totalChecks := len(catOf)

	// A check fails for this target when at least one open finding names it
	// (counted once, not once per site, so a big repository is not punished for size).
	failed := map[string]finding.Finding{}
	filesWith := map[string]bool{}
	open := 0
	for _, f := range in.Findings {
		if f.AISuggested() {
			continue // a model's suggestion is not a rule outcome
		}
		if _, ok := catOf[f.CheckID]; !ok {
			continue
		}
		open++
		if prev, seen := failed[f.CheckID]; !seen || severityWeight(f) > severityWeight(prev) {
			failed[f.CheckID] = f
		}
		if f.Location.File != "" {
			filesWith[f.Location.File] = true
		}
	}
	failedByCat := map[string]int{}
	for id := range failed {
		failedByCat[catOf[id]]++
	}
	ratio := func(failedN, total int) (float64, bool) {
		if total == 0 {
			return 0, false
		}
		return clamp01(float64(failedN) / float64(total)), true
	}

	codeData := (in.Scanned || len(in.Findings) > 0) && totalChecks > 0

	// ── FI: 1 − (0.25·EH + 0.25·OC + 0.15·TC + 0.20·DR + 0.15·CC) ──────────
	if codeData {
		eh, _ := ratio(failedByCat[catStability], totalByCat[catStability])
		oc, _ := ratio(failedByCat[catObservability], totalByCat[catObservability])
		if in.Runtime != nil && in.Runtime.Requests > 0 {
			// Blend what the code says with what production shows.
			eh = clamp01(0.5*eh + 0.5*in.Runtime.ErrorRate)
			oc = clamp01(0.5*oc + 0.5*(1-clamp01(in.Runtime.LogsWithTrace)))
		}
		const tc = 0.5 // test coverage is not known to the engine: neutral
		depFailed, depTotal := 0, 0
		for cat := range catDependency {
			depFailed += failedByCat[cat]
			depTotal += totalByCat[cat]
		}
		dr, ok := ratio(depFailed, depTotal)
		if !ok {
			dr = 0.5
		}
		cc := clamp01(float64(len(failed)) / float64(totalChecks)) // 1 − overall pass rate
		fi := 1 - (0.25*eh + 0.25*oc + 0.15*tc + 0.20*dr + 0.15*cc)
		m.Indices[FI] = Value{Value: score100(fi), HasData: true, N: totalChecks}
	}

	// ── GC: 1 − Σ(severity·violations) / maxRisk ──────────────────────────
	if codeData && maxRisk > 0 {
		var risk float64
		for _, f := range failed {
			risk += severityWeight(f) * math.Max(f.Weight, 0)
		}
		m.Indices[GC] = Value{Value: score100(1 - risk/maxRisk), HasData: true, N: totalChecks}
	}

	// ── CV: 1 − (0.5·churn + 0.4·hotspots + 0.1·revert) ───────────────────
	// churn is open findings against an expected 20 per scan; hotspots is the
	// share of checked files with a finding; revert needs git history: 0.
	if codeData {
		churn := clamp01(float64(open) / 20)
		hot := 0.0
		if in.Files > 0 {
			hot = clamp01(float64(len(filesWith)) / float64(in.Files))
		}
		m.Indices[CV] = Value{Value: score100(1 - (0.5*churn + 0.4*hot)), HasData: true, N: maxInt(in.Files, open)}
	}

	if rt := in.Runtime; rt != nil {
		// ── RS: 1 − (0.4·ER + 0.1·LT + 0.4·ME + 0.1·CR) ───────────────────
		// ME (CPU and memory) and CR (restarts) need host metrics the engine
		// may not receive: they count as 0, exactly as in the normal PRI.
		if rt.Requests > 0 {
			lt := 0.0
			if rt.P95Ms > 0 {
				lt = clamp01((rt.P95Ms - 500) / 500)
			}
			rs := 1 - (0.4*clamp01(rt.ErrorRate) + 0.1*lt)
			m.Indices[RS] = Value{Value: score100(rs), HasData: true, N: clampInt64(rt.Requests)}
		}
		// ── DI: pre-merge pass rate minus production pass rate, never below 0 ─
		if rt.SignalsTotal > 0 && codeData {
			dev := 1 - float64(len(failed))/float64(totalChecks)
			prod := 1 - float64(rt.SignalsFiring)/float64(rt.SignalsTotal)
			m.Indices[DI] = Value{Value: score100(1 - math.Max(0, dev-prod)), HasData: true, N: rt.SignalsTotal}
		}
	}
	return m
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func clampInt64(v int64) int {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int(v)
}

// ── What is sent ────────────────────────────────────────────────────────────

// TargetPayload is one target as the cloud receives it: an opaque handle and
// numbers. There is deliberately no field that could carry a name.
type TargetPayload struct {
	Handle  string           `json:"handle"`
	Kind    string           `json:"kind"`
	Indices map[string]Value `json:"indices"`
}

// Payload is the whole upload. It is what `cloud sync --dry-run` prints.
type Payload struct {
	EngineVersion string          `json:"engine_version,omitempty"`
	RulesVersion  string          `json:"rules_version,omitempty"`
	MeasuredAt    string          `json:"measured_at"`
	Targets       []TargetPayload `json:"targets"`
}

// BuildPayload keeps only the targets and indices that have data, in a stable
// order. Targets with nothing to measure are not sent.
func BuildPayload(salt []byte, ms []Measurement) []TargetPayload {
	var out []TargetPayload
	for _, m := range ms {
		idx := map[string]Value{}
		for k, v := range m.Indices {
			if v.HasData {
				idx[k] = v
			}
		}
		if len(idx) == 0 {
			continue
		}
		out = append(out, TargetPayload{Handle: Handle(salt, m.Kind, m.Name), Kind: m.Kind, Indices: idx})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Handle < out[j].Handle })
	return out
}
