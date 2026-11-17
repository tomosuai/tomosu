// Package pri collects what the engine knows for the Production Reliability
// Index (CLAUDE.md §7).
//
// The engine only reports facts. It does not compute any index, weight or
// score: the cloud turns these facts into the PRI with the same code that
// scores a plugin scan, so a repository gives the same PRI whichever way it
// was measured.
//
// The facts have the shape of what a scan returns (rules grouped by
// category, each passed or failed with its weight), plus counts of
// recommendations and files, and production aggregates from OpenTelemetry
// when they exist. Everything is deterministic: rule outcomes come from the
// rule engine. Findings a model suggested (the Tomosu agent) are sent
// together with the rule findings of the same scan, each marked with its
// source.
//
// What leaves the engine is a Payload: facts keyed by an opaque handle.
// Names of repositories, services, files and findings never leave
// (CLAUDE.md §9); the handle-to-name map stays on this machine.
package pri

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

// PayloadVersion is the version of the facts format the cloud is sent.
const PayloadVersion = 2

// Index keys, the codes the cloud scores. The engine does not compute them;
// they name the indices in the scores the cloud sends back.
const (
	FI = "fi" // fragility
	GC = "gc" // guardrail compliance
	CV = "cv" // code volatility
	DI = "di" // drift
	RS = "rs" // runtime signals
)

// Target kinds.
const (
	KindRepo    = "repo"
	KindService = "service"
)

// Source says who decided a rule failed.
const (
	SourceRule = "rule" // the rule engine
	SourceLLM  = "llm"  // a model suggestion (the Tomosu agent)
)

// Limits that keep a payload bounded.
const (
	maxRecFiles = 5000
)

// pluginNames are the category names the plugin's scans use for the
// categories both share. The cloud's scoring reads them by name.
var pluginNames = map[string]string{
	"01": "Stability (Shield)",
	"02": "Observability (Eyes)",
	"11": "Traffic Management",
	"12": "Async Messaging",
	"13": "Database Performance",
}

// Rule is one rule of a category with its outcome.
type Rule struct {
	ID     string  `json:"rule_id"`
	Weight float64 `json:"weight"`
	Passed bool    `json:"passed"`
	Source string  `json:"source"`
}

// Category is a group of rules with the weights that passed and the total.
type Category struct {
	Name   string  `json:"category"`
	Passed float64 `json:"passed_weights"`
	Total  float64 `json:"total_possible_weights"`
	Rules  []Rule  `json:"rules,omitempty"`
}

// Dev is what the code says: the pre-merge side.
type Dev struct {
	Categories []Category `json:"categories"`
	// RecFiles has one entry per recommendation (open finding): the handle of
	// the file it is in, or "" when it names no file.
	RecFiles []string `json:"recommendation_files"`
	// FilesTotal is how many files were checked.
	FilesTotal int `json:"files_total"`
}

// Prod is what production shows, grouped like Dev.
type Prod struct {
	Categories []Category `json:"categories,omitempty"`
	P95Ms      int        `json:"p95_ms,omitempty"`
}

// Logs are the log lines seen for a service, by level.
type Logs struct {
	Info  int64 `json:"info"`
	Warn  int64 `json:"warn"`
	Error int64 `json:"error"`
	// MissingTracePct is the share of log lines with no trace id, 0..100.
	// Nil when the service has no logs to judge.
	MissingTracePct *float64 `json:"missing_trace_pct,omitempty"`
}

// Facts is everything reported for one target.
type Facts struct {
	Dev  *Dev  `json:"dev,omitempty"`
	Prod *Prod `json:"prod,omitempty"`
	Logs *Logs `json:"logs,omitempty"`
}

// Measurement is the result for one target. Name and RecNames stay on this
// machine: BuildPayload replaces them with handles.
type Measurement struct {
	Kind  string
	Name  string
	Facts Facts
	// RecNames is "repo\x00file" for every entry of Facts.Dev.RecFiles.
	RecNames []string
}

// Runtime is what a service did in production.
type Runtime struct {
	Requests int64
	P95Ms    float64
	// Log lines by level since the engine started counting. Error includes
	// fatal.
	LogInfo, LogWarn, LogError int64
	// LogTemplates is how many distinct log statements were seen;
	// LogsWithTrace is the share of log lines carrying a trace id, 0..1.
	LogTemplates  int
	LogsWithTrace float64
	// Firing are the ids of the runtime signals active now.
	Firing map[string]bool
}

// Input is everything needed to collect one target.
type Input struct {
	Kind string // KindRepo or KindService
	Name string // stays on this machine
	// Scanned says the code was checked (an index or scan exists), so the
	// code side can speak even when no finding is open.
	Scanned bool
	// Findings are every open finding of this target: rule findings and
	// findings a model suggested.
	Findings []finding.Finding
	// Checks are the scored pre-merge checks this target was checked against;
	// Signals are the scored runtime signals.
	Checks, Signals []*rules.Check
	// CategoryName returns the name of a category id ("" when unknown).
	CategoryName func(id string) string
	// Files is how many files were checked (0 when unknown).
	Files int
	// Runtime is nil when the target has no production data.
	Runtime *Runtime
}

// Handle is the opaque id the cloud knows a target (or a file) by. It is an
// HMAC keyed by a random salt that never leaves this install, so the cloud
// cannot recover or match names, and the same name on two installs gets two
// handles.
func Handle(salt []byte, kind, name string) string {
	h := hmac.New(sha256.New, salt)
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(name))
	return hex.EncodeToString(h.Sum(nil))[:32]
}

func (in Input) catName(id string) string {
	if n, ok := pluginNames[id]; ok {
		return n
	}
	if in.CategoryName != nil {
		if n := in.CategoryName(id); n != "" {
			return n
		}
	}
	return id
}

// Collect gathers the facts of one target.
func Collect(in Input) Measurement {
	m := Measurement{Kind: in.Kind, Name: in.Name}

	// Scored pre-merge checks, by id; the category id of each.
	catOf := map[string]string{}
	var ordered []*rules.Check
	for _, c := range in.Checks {
		if c == nil || c.Kind != rules.KindPreMerge || !c.Scored() {
			continue
		}
		catOf[c.ID] = c.Category
		ordered = append(ordered, c)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })

	// A rule fails when at least one open finding names it (counted once, not
	// once per site). Model suggestions are not rules of the matrix: each one
	// is its own failed rule, in the category it names.
	failed := map[string]bool{}
	var llm []finding.Finding
	var recs []finding.Finding
	for _, f := range in.Findings {
		if f.AISuggested() {
			llm = append(llm, f)
			recs = append(recs, f)
			continue
		}
		if _, ok := catOf[f.CheckID]; !ok {
			continue
		}
		failed[f.CheckID] = true
		recs = append(recs, f)
	}

	haveCode := (in.Scanned || len(in.Findings) > 0) && (len(ordered) > 0 || len(llm) > 0)
	idOfName := map[string]string{} // category name -> category id
	if haveCode {
		cats := map[string]*Category{}
		get := func(id string) *Category {
			name := in.catName(id)
			idOfName[name] = id
			c := cats[name]
			if c == nil {
				c = &Category{Name: name}
				cats[name] = c
			}
			return c
		}
		for _, c := range ordered {
			w := math.Max(c.Weight, 0)
			cat := get(c.Category)
			ok := !failed[c.ID]
			cat.Total += w
			if ok {
				cat.Passed += w
			}
			cat.Rules = append(cat.Rules, Rule{ID: c.ID, Weight: w, Passed: ok, Source: SourceRule})
		}
		n := 0
		for _, f := range llm {
			if f.Category == "" {
				continue // counted as a recommendation only
			}
			n++
			w := f.Weight
			if w <= 0 {
				w = 0.5
			}
			cat := get(f.Category)
			cat.Total += w
			cat.Rules = append(cat.Rules, Rule{ID: fmt.Sprintf("llm.%d", n), Weight: w, Passed: false, Source: SourceLLM})
		}
		d := &Dev{FilesTotal: in.Files}
		names := make([]string, 0, len(cats))
		for k := range cats {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			d.Categories = append(d.Categories, *cats[k])
		}
		for i, f := range recs {
			if i >= maxRecFiles {
				break
			}
			if f.Location.File == "" {
				m.RecNames = append(m.RecNames, "")
			} else {
				m.RecNames = append(m.RecNames, f.Location.Repo+"\x00"+f.Location.File)
			}
			d.RecFiles = append(d.RecFiles, "")
		}
		m.Facts.Dev = d
	}

	if rt := in.Runtime; rt != nil {
		if rt.Requests > 0 || len(rt.Firing) > 0 {
			p := &Prod{P95Ms: int(math.Round(rt.P95Ms))}
			if m.Facts.Dev != nil {
				p.Categories = prodCategories(m.Facts.Dev, idOfName, ordered, in.Signals, rt.Firing)
			}
			m.Facts.Prod = p
		}
		if total := rt.LogInfo + rt.LogWarn + rt.LogError; total > 0 {
			l := &Logs{Info: rt.LogInfo, Warn: rt.LogWarn, Error: rt.LogError}
			if rt.LogTemplates > 0 {
				pct := math.Round((1-math.Min(1, math.Max(0, rt.LogsWithTrace)))*1000) / 10
				l.MissingTracePct = &pct
			}
			m.Facts.Logs = l
		}
	}
	return m
}

// prodCategories groups the runtime signals like the pre-merge categories.
// A signal belongs to the category of the pre-merge check that names it in
// pairs_with (the lowest category id when several do); a category with no
// paired signal shows nothing different in production, so it repeats its
// pre-merge result and adds no drift.
func prodCategories(dev *Dev, idOfName map[string]string, checks, signals []*rules.Check, firing map[string]bool) []Category {
	signalCat := map[string]string{}
	for _, c := range checks {
		for _, s := range c.PairsWith {
			if prev, ok := signalCat[s]; !ok || c.Category < prev {
				signalCat[s] = c.Category
			}
		}
	}
	sigs := append([]*rules.Check(nil), signals...)
	sort.Slice(sigs, func(i, j int) bool { return sigs[i].ID < sigs[j].ID })

	var out []Category
	for _, dc := range dev.Categories {
		id := idOfName[dc.Name]
		pc := Category{Name: dc.Name}
		for _, s := range sigs {
			if s == nil || signalCat[s.ID] != id || s.Weight <= 0 {
				continue
			}
			ok := !firing[s.ID]
			pc.Total += s.Weight
			if ok {
				pc.Passed += s.Weight
			}
			pc.Rules = append(pc.Rules, Rule{ID: s.ID, Weight: s.Weight, Passed: ok, Source: SourceRule})
		}
		if len(pc.Rules) == 0 {
			pc.Passed, pc.Total = dc.Passed, dc.Total
		}
		out = append(out, pc)
	}
	return out
}

// ── What is sent ────────────────────────────────────────────────────────────

// TargetPayload is one target as the cloud receives it: an opaque handle and
// facts. There is deliberately no field that could carry a name.
type TargetPayload struct {
	Handle string `json:"handle"`
	Kind   string `json:"kind"`
	Facts
}

// Payload is the whole upload. It is what `cloud sync --dry-run` prints.
type Payload struct {
	PayloadVersion int             `json:"payload_version"`
	EngineVersion  string          `json:"engine_version,omitempty"`
	RulesVersion   string          `json:"rules_version,omitempty"`
	MeasuredAt     string          `json:"measured_at"`
	Targets        []TargetPayload `json:"targets"`
}

// BuildPayload turns measurements into targets keyed by handle, in a stable
// order. Targets with nothing to report are not sent.
func BuildPayload(salt []byte, ms []Measurement) []TargetPayload {
	var out []TargetPayload
	for _, m := range ms {
		if m.Facts.Dev == nil && m.Facts.Logs == nil {
			continue
		}
		f := m.Facts
		if f.Dev != nil {
			d := *f.Dev
			d.Categories = anonymise(d.Categories)
			d.RecFiles = make([]string, len(m.RecNames))
			for i, n := range m.RecNames {
				if n != "" {
					d.RecFiles[i] = Handle(salt, "file", n)
				}
			}
			f.Dev = &d
		}
		if f.Prod != nil {
			pr := *f.Prod
			pr.Categories = anonymise(pr.Categories)
			f.Prod = &pr
		}
		out = append(out, TargetPayload{Handle: Handle(salt, m.Kind, m.Name), Kind: m.Kind, Facts: f})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Handle < out[j].Handle })
	return out
}

// anonymise replaces every rule id with an ordinal. The score does not depend
// on the id, and the id of a customer's own rule is theirs to keep.
func anonymise(in []Category) []Category {
	out := make([]Category, len(in))
	n := 0
	for i, c := range in {
		out[i] = c
		out[i].Rules = make([]Rule, len(c.Rules))
		for j, r := range c.Rules {
			n++
			r.ID = fmt.Sprintf("r%d", n)
			out[i].Rules[j] = r
		}
	}
	return out
}
