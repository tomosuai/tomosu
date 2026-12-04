// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package audit builds audit reports: which repositories and files were
// checked and when, what was found and how much of the code it touches
// (the reliability weakness rate), which agents ran, what people decided
// and what changed. The same report is shown in the console (Audit reports),
// returned by the API and printed by `audit` as text, JSON or CSV.
//
// The weakness rate is the share of indexed files (and of functions) with at
// least one open finding. It is a coverage measure, not a score: one file
// with ten findings counts once.
package audit

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/indexer"
)

// Code is one repository's indexed code.
type Code struct {
	Repo     string
	Commit   string
	Services []string
	Loaded   time.Time
	Index    *indexer.Index
}

// Input is everything a report is built from.
type Input struct {
	Since, Until time.Time
	Code         []Code
	// Findings are the open findings now (rejected ones excluded).
	Findings []finding.Finding
	Events   []events.Event
	PRs      []fixpr.Record
}

// Summary is the whole report in a few numbers.
type Summary struct {
	Repos                 int            `json:"repos"`
	Files                 int            `json:"files"`
	FilesWithFindings     int            `json:"files_with_findings"`
	FileWeaknessRate      float64        `json:"file_weakness_rate"`
	Functions             int            `json:"functions"`
	FunctionsWithFindings int            `json:"functions_with_findings"`
	FunctionWeaknessRate  float64        `json:"function_weakness_rate"`
	OpenFindings          int            `json:"open_findings"`
	ByLabel               map[string]int `json:"by_label"`
	// ByRoute counts open findings by how each was produced: a rule with
	// its own fix, a fix the model drafted, guidance, or a pattern the
	// model found. The keys are finding.Route* .
	ByRoute map[string]int `json:"by_route"`
	// Cases totals what the model did in the period, by its three cases.
	Cases Cases `json:"model_cases"`
	// OriginRoute crosses where a finding came from with how it was
	// produced: "Pre-merge review/rule-fix", "Runtime/model-found" and so
	// on. Pre-merge and runtime findings alike can come from a rule or
	// from the model, and only the cross says which.
	OriginRoute   map[string]int `json:"by_origin_and_route"`
	Scans         int            `json:"scans"`
	AgentRuns     int            `json:"agent_runs"`
	ModelRequests int            `json:"model_requests"`
	Accepted      int            `json:"accepted"`
	Rejected      int            `json:"rejected"`
	PRsOpened     int            `json:"fix_prs_opened"`
	PRsMerged     int            `json:"fix_prs_merged"`
	Changes       int            `json:"changes"`
}

// Repo is one repository's part.
type Repo struct {
	Repo                  string         `json:"repo"`
	Commit                string         `json:"commit,omitempty"`
	Services              []string       `json:"services,omitempty"`
	IndexedAt             *time.Time     `json:"indexed_at,omitempty"`
	LastScan              *time.Time     `json:"last_scan,omitempty"`
	Files                 int            `json:"files"`
	FilesWithFindings     int            `json:"files_with_findings"`
	FileWeaknessRate      float64        `json:"file_weakness_rate"`
	Functions             int            `json:"functions"`
	FunctionsWithFindings int            `json:"functions_with_findings"`
	FunctionWeaknessRate  float64        `json:"function_weakness_rate"`
	OpenFindings          int            `json:"open_findings"`
	ByLabel               map[string]int `json:"by_label"`
	ByRoute               map[string]int `json:"by_route"`
	OriginRoute           map[string]int `json:"by_origin_and_route"`
	ByCategory            map[string]int `json:"by_category"`
	// Activity in the period, counted per repository so a report narrowed
	// to one repository adds up without guessing at the rows.
	Scans         int `json:"scans"`
	AgentRuns     int `json:"agent_runs"`
	ModelRequests int `json:"model_requests"`
	Accepted      int `json:"accepted"`
	Rejected      int `json:"rejected"`
	PRsOpened     int `json:"fix_prs_opened"`
	PRsMerged     int `json:"fix_prs_merged"`
	Changes       int `json:"changes"`
}

// File is one file with open findings.
type File struct {
	Repo      string   `json:"repo"`
	File      string   `json:"file"`
	Findings  int      `json:"findings"`
	Functions []string `json:"functions"`
	Checks    []string `json:"checks"`
	Labels    []string `json:"labels"`
}

// Scan is one scan or findings snapshot.
type Scan struct {
	At       time.Time      `json:"at"`
	Source   string         `json:"source"`
	Repo     string         `json:"repo,omitempty"`
	Findings int            `json:"findings"`
	ByLabel  map[string]int `json:"by_label,omitempty"`
}

// AgentRun is one model-assist run.
type AgentRun struct {
	At        time.Time `json:"at"`
	Mode      string    `json:"mode"`
	Repo      string    `json:"repo,omitempty"`
	Provider  string    `json:"provider,omitempty"`
	Requests  int       `json:"requests"`
	Confirmed int       `json:"confirmed"`
	Doubted   int       `json:"doubted"`
	Drafted   int       `json:"fixes_drafted"`
	// DraftsFailed counts drafts that did not pass verification, including
	// repairs: case 2 and case 3 produce written guidance instead when
	// nothing passed, and a report that showed only the successes would
	// read as if the model always succeeded.
	DraftsFailed int `json:"drafts_failed"`
	// FixUnsuitable is case 1 handing a finding to case 2: the model judged
	// the template fix a poor match and an alternative was drafted.
	FixUnsuitable int `json:"fix_unsuitable"`
	// Reused counts verdicts taken from local memory, with no request made.
	Reused      int `json:"reused"`
	NewPatterns int `json:"new_patterns"`
	// Shadow and Ungrounded are case 3's own: patterns kept out of sight
	// until their bar is passed, and claims the engine could not ground in
	// the indexed facts and therefore dropped.
	Shadow     int    `json:"shadow"`
	Ungrounded int    `json:"ungrounded"`
	Stopped    string `json:"stopped,omitempty"`
}

// Activity is one decision or change.
type Activity struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Actor  string    `json:"actor,omitempty"`
	Repo   string    `json:"repo,omitempty"`
	What   string    `json:"what"`
	Source string    `json:"source,omitempty"`
}

// Cases totals model assist's work over the period, in the three cases it
// routes through. Case 1 checks a rule's own fix, case 2 writes one where
// the rule has none, case 3 looks where no rule matched.
type Cases struct {
	Confirmed     int `json:"case1_confirmed"`
	Doubted       int `json:"case1_doubted"`
	FixUnsuitable int `json:"case1_fix_unsuitable"`
	Reused        int `json:"case1_reused_from_memory"`
	Drafted       int `json:"case23_fixes_drafted"`
	DraftsFailed  int `json:"case23_drafts_failed"`
	NewPatterns   int `json:"case3_patterns_found"`
	Shadow        int `json:"case3_kept_in_shadow"`
	Ungrounded    int `json:"case3_dropped_ungrounded"`
}

// Report is an audit report.
type Report struct {
	GeneratedAt time.Time  `json:"generated_at"`
	Since       time.Time  `json:"since"`
	Until       time.Time  `json:"until"`
	Summary     Summary    `json:"summary"`
	Repos       []Repo     `json:"repos"`
	Files       []File     `json:"files"`
	Scans       []Scan     `json:"scans"`
	AgentRuns   []AgentRun `json:"agent_runs"`
	Activity    []Activity `json:"activity"`
}

func rate(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func label(o finding.Origin) string { return o.Label() }

// Build makes the report.
func Build(in Input) Report {
	r := Report{GeneratedAt: time.Now().UTC(), Since: in.Since, Until: in.Until, Repos: []Repo{}, Files: []File{}, Scans: []Scan{}, AgentRuns: []AgentRun{}, Activity: []Activity{}}
	r.Summary.ByLabel, r.Summary.ByRoute = map[string]int{}, map[string]int{}
	r.Summary.OriginRoute = map[string]int{}
	repos := map[string]*Repo{}
	get := func(name string) *Repo {
		if repos[name] == nil {
			repos[name] = &Repo{Repo: name, ByLabel: map[string]int{}, ByRoute: map[string]int{}, OriginRoute: map[string]int{}, ByCategory: map[string]int{}}
		}
		return repos[name]
	}
	// Indexed code: files and functions.
	indexed := map[string]map[string]bool{} // repo → file → indexed
	for _, c := range in.Code {
		rp := get(c.Repo)
		rp.Commit, rp.Services = c.Commit, c.Services
		if !c.Loaded.IsZero() {
			t := c.Loaded.UTC()
			rp.IndexedAt = &t
		}
		if c.Index == nil {
			continue
		}
		indexed[c.Repo] = map[string]bool{}
		for _, f := range c.Index.Files {
			indexed[c.Repo][f.Path] = true
			rp.Files++
			for _, s := range f.Sites {
				if s.Kind == "function" {
					rp.Functions++
				}
			}
		}
	}
	// Open findings.
	type fileKey struct{ repo, file string }
	files := map[fileKey]*File{}
	fnHit := map[string]map[string]bool{} // repo → file|symbol
	for _, f := range in.Findings {
		rp := get(f.Location.Repo)
		rp.OpenFindings++
		rp.ByLabel[label(f.Origin)]++
		rp.ByRoute[finding.RouteOf(f).Key]++
		rp.OriginRoute[label(f.Origin)+"/"+finding.RouteOf(f).Key]++
		rp.ByCategory[f.Category]++
		r.Summary.ByLabel[label(f.Origin)]++
		r.Summary.ByRoute[finding.RouteOf(f).Key]++
		r.Summary.OriginRoute[label(f.Origin)+"/"+finding.RouteOf(f).Key]++
		if f.Location.File == "" {
			continue
		}
		k := fileKey{f.Location.Repo, f.Location.File}
		if files[k] == nil {
			files[k] = &File{Repo: k.repo, File: k.file}
		}
		fl := files[k]
		fl.Findings++
		fl.Checks = addOnce(fl.Checks, f.CheckID)
		fl.Labels = addOnce(fl.Labels, label(f.Origin))
		if f.Location.Symbol != "" {
			fl.Functions = addOnce(fl.Functions, f.Location.Symbol)
			if fnHit[k.repo] == nil {
				fnHit[k.repo] = map[string]bool{}
			}
			fnHit[k.repo][k.file+"|"+f.Location.Symbol] = true
		}
	}
	for _, fl := range files {
		rp := get(fl.Repo)
		// Count a file toward the rate only when it is part of the index
		// (or when there is no index for the repository at all).
		if idx, ok := indexed[fl.Repo]; !ok || idx[fl.File] {
			rp.FilesWithFindings++
		}
		r.Files = append(r.Files, *fl)
	}
	for repo, m := range fnHit {
		get(repo).FunctionsWithFindings = len(m)
	}
	// The log: scans, agents, decisions and changes in the period.
	for _, e := range in.Events {
		if e.At.Before(in.Since) || e.At.After(in.Until) {
			continue
		}
		switch e.Kind {
		case events.KindScan:
			r.Scans = append(r.Scans, Scan{At: e.At, Source: e.Source, Repo: e.Repo, Findings: e.Count, ByLabel: counts(e.Data, "by_label")})
			if e.Repo != "" {
				rp := get(e.Repo)
				rp.Scans++
				if rp.LastScan == nil || e.At.After(*rp.LastScan) {
					t := e.At
					rp.LastScan = &t
				}
			}
		case events.KindModelRun:
			r.AgentRuns = append(r.AgentRuns, AgentRun{At: e.At, Mode: e.Source, Repo: e.Repo, Provider: e.Label, Requests: num(e.Data, "requests"),
				Confirmed: num(e.Data, "confirmed"), Doubted: num(e.Data, "doubted"), Drafted: num(e.Data, "fixes_drafted"),
				DraftsFailed: num(e.Data, "drafts_failed"), FixUnsuitable: num(e.Data, "fix_unsuitable"), Reused: num(e.Data, "reused"),
				NewPatterns: num(e.Data, "new_patterns"), Shadow: num(e.Data, "shadow"), Ungrounded: num(e.Data, "ungrounded"),
				Stopped: str(e.Data, "stopped")})
			r.Summary.ModelRequests += num(e.Data, "requests")
			c := &r.Summary.Cases
			c.Confirmed += num(e.Data, "confirmed")
			c.Doubted += num(e.Data, "doubted")
			c.FixUnsuitable += num(e.Data, "fix_unsuitable")
			c.Reused += num(e.Data, "reused")
			c.Drafted += num(e.Data, "fixes_drafted")
			c.DraftsFailed += num(e.Data, "drafts_failed")
			c.NewPatterns += num(e.Data, "new_patterns")
			c.Shadow += num(e.Data, "shadow")
			c.Ungrounded += num(e.Data, "ungrounded")
			if e.Repo != "" {
				rp := get(e.Repo)
				rp.AgentRuns++
				rp.ModelRequests += num(e.Data, "requests")
			}
		case events.KindReaction:
			what := e.Label + " " + e.CheckID
			if e.Detail != "" {
				what += " (" + e.Detail + ")"
			}
			switch e.Label {
			case "accepted":
				r.Summary.Accepted++
				if e.Repo != "" {
					get(e.Repo).Accepted++
				}
			case "rejected":
				r.Summary.Rejected++
				if e.Repo != "" {
					get(e.Repo).Rejected++
				}
			}
			r.Activity = append(r.Activity, Activity{At: e.At, Kind: "decision", Actor: actorOf(e), Repo: e.Repo, What: what, Source: e.Source})
		case events.KindFixPR:
			r.Activity = append(r.Activity, Activity{At: e.At, Kind: "fix pull request", Actor: e.Actor, Repo: e.Repo, What: e.Label + " " + e.Detail, Source: e.Source})
		case events.KindRuleChange, events.KindSetting, events.KindAccess, events.KindContribution, events.KindPublish:
			what := strings.TrimSpace(e.Label + " " + e.CheckID + " " + e.Detail)
			r.Activity = append(r.Activity, Activity{At: e.At, Kind: kindName(e.Kind), Actor: e.Actor, Repo: e.Repo, What: what, Source: e.Source})
			r.Summary.Changes++
			if e.Repo != "" {
				get(e.Repo).Changes++
			}
		}
	}
	for _, p := range in.PRs {
		if !p.OpenedAt.Before(in.Since) && !p.OpenedAt.After(in.Until) {
			r.Summary.PRsOpened++
			if p.Repo != "" {
				get(p.Repo).PRsOpened++
			}
			if p.State == fixpr.StateMerged {
				r.Summary.PRsMerged++
				if p.Repo != "" {
					get(p.Repo).PRsMerged++
				}
			}
		}
	}
	// Totals and rates.
	names := make([]string, 0, len(repos))
	for n := range repos {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		rp := repos[n]
		rp.FileWeaknessRate = rate(rp.FilesWithFindings, rp.Files)
		rp.FunctionWeaknessRate = rate(rp.FunctionsWithFindings, rp.Functions)
		r.Repos = append(r.Repos, *rp)
		s := &r.Summary
		// Rates only count repositories whose code index is known.
		if rp.Files > 0 {
			s.Files += rp.Files
			s.FilesWithFindings += rp.FilesWithFindings
		}
		if rp.Functions > 0 {
			s.Functions += rp.Functions
			s.FunctionsWithFindings += rp.FunctionsWithFindings
		}
		s.OpenFindings += rp.OpenFindings
	}
	r.Summary.Repos = len(r.Repos)
	r.Summary.FileWeaknessRate = rate(r.Summary.FilesWithFindings, r.Summary.Files)
	r.Summary.FunctionWeaknessRate = rate(r.Summary.FunctionsWithFindings, r.Summary.Functions)
	r.Summary.Scans, r.Summary.AgentRuns = len(r.Scans), len(r.AgentRuns)
	sort.Slice(r.Files, func(i, j int) bool {
		if r.Files[i].Findings != r.Files[j].Findings {
			return r.Files[i].Findings > r.Files[j].Findings
		}
		return r.Files[i].Repo+r.Files[i].File < r.Files[j].Repo+r.Files[j].File
	})
	newest := func(a, b time.Time) bool { return a.After(b) }
	sort.SliceStable(r.Scans, func(i, j int) bool { return newest(r.Scans[i].At, r.Scans[j].At) })
	sort.SliceStable(r.AgentRuns, func(i, j int) bool { return newest(r.AgentRuns[i].At, r.AgentRuns[j].At) })
	sort.SliceStable(r.Activity, func(i, j int) bool { return newest(r.Activity[i].At, r.Activity[j].At) })
	return r
}

func kindName(k string) string {
	switch k {
	case events.KindRuleChange:
		return "rule change"
	case events.KindSetting:
		return "setting"
	case events.KindAccess:
		return "access"
	case events.KindContribution:
		return "contribution"
	case events.KindPublish:
		return "publish"
	}
	return k
}

func actorOf(e events.Event) string {
	if e.Actor != "" {
		return e.Actor
	}
	if _, who, ok := strings.Cut(e.Source, ":"); ok {
		return who
	}
	return ""
}

func addOnce(l []string, s string) []string {
	for _, x := range l {
		if x == s {
			return l
		}
	}
	return append(l, s)
}

func num(m map[string]any, k string) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func counts(m map[string]any, k string) map[string]int {
	out := map[string]int{}
	switch mm := m[k].(type) {
	case map[string]any:
		for kk, v := range mm {
			if f, ok := v.(float64); ok {
				out[kk] = int(f)
			}
		}
	case map[string]int:
		for kk, v := range mm {
			out[kk] = v
		}
	}
	return out
}

// Pct formats a rate as a percentage.
func Pct(f float64) string { return strconv.FormatFloat(f*100, 'f', 1, 64) + "%" }

// --- output ---

// JSON writes the report as JSON.
func (r Report) JSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// Tables a report can be written as CSV.
var Tables = []string{"repos", "files", "scans", "agents", "activity"}

// CSV writes one table of the report.
func (r Report) CSV(w io.Writer, table string) error {
	cw := csv.NewWriter(w)
	stamp := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	var rows [][]string
	switch table {
	case "", "repos":
		rows = append(rows, []string{"repo", "commit", "indexed_at", "last_scan", "files", "files_with_findings", "file_weakness_pct", "functions", "functions_with_findings", "function_weakness_pct", "open_findings", "pre_merge_and_runtime", "runtime", "pre_merge"})
		for _, x := range r.Repos {
			rows = append(rows, []string{x.Repo, x.Commit, stamp(x.IndexedAt), stamp(x.LastScan), itoa(x.Files), itoa(x.FilesWithFindings), pct(x.FileWeaknessRate),
				itoa(x.Functions), itoa(x.FunctionsWithFindings), pct(x.FunctionWeaknessRate), itoa(x.OpenFindings),
				itoa(x.ByLabel[finding.OriginBoth.Label()]), itoa(x.ByLabel[finding.OriginRuntime.Label()]), itoa(x.ByLabel[finding.OriginPreMerge.Label()])})
		}
	case "files":
		rows = append(rows, []string{"repo", "file", "findings", "functions", "checks", "labels"})
		for _, x := range r.Files {
			rows = append(rows, []string{x.Repo, x.File, itoa(x.Findings), strings.Join(x.Functions, " "), strings.Join(x.Checks, " "), strings.Join(x.Labels, "; ")})
		}
	case "scans":
		rows = append(rows, []string{"at", "source", "repo", "findings"})
		for _, x := range r.Scans {
			rows = append(rows, []string{x.At.UTC().Format(time.RFC3339), x.Source, x.Repo, itoa(x.Findings)})
		}
	case "agents":
		rows = append(rows, []string{"at", "mode", "repo", "provider", "requests", "confirmed", "doubted", "fix_unsuitable", "reused",
			"fixes_drafted", "drafts_failed", "new_patterns", "shadow", "ungrounded", "stopped"})
		for _, x := range r.AgentRuns {
			rows = append(rows, []string{x.At.UTC().Format(time.RFC3339), x.Mode, x.Repo, x.Provider, itoa(x.Requests), itoa(x.Confirmed), itoa(x.Doubted),
				itoa(x.FixUnsuitable), itoa(x.Reused), itoa(x.Drafted), itoa(x.DraftsFailed), itoa(x.NewPatterns), itoa(x.Shadow), itoa(x.Ungrounded), x.Stopped})
		}
	case "activity":
		rows = append(rows, []string{"at", "kind", "actor", "repo", "what", "source"})
		for _, x := range r.Activity {
			rows = append(rows, []string{x.At.UTC().Format(time.RFC3339), x.Kind, x.Actor, x.Repo, x.What, x.Source})
		}
	default:
		return fmt.Errorf("unknown table %q; use one of %s", table, strings.Join(Tables, ", "))
	}
	if err := cw.WriteAll(rows); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func itoa(n int) string      { return strconv.Itoa(n) }
func pct(f float64) string   { return strconv.FormatFloat(f*100, 'f', 1, 64) }
func day(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// Text writes the report for reading.
func (r Report) Text(w io.Writer) {
	s := r.Summary
	fmt.Fprintf(w, "Audit report, %s to %s\n\n", r.Since.Local().Format("2006-01-02"), r.Until.Local().Format("2006-01-02"))
	fmt.Fprintf(w, "Repositories:          %d\n", s.Repos)
	fmt.Fprintf(w, "Files checked:         %d, %d with open findings (reliability weakness rate %s)\n", s.Files, s.FilesWithFindings, Pct(s.FileWeaknessRate))
	fmt.Fprintf(w, "Functions checked:     %d, %d with open findings (%s)\n", s.Functions, s.FunctionsWithFindings, Pct(s.FunctionWeaknessRate))
	fmt.Fprintf(w, "Open findings:         %d", s.OpenFindings)
	for _, l := range []finding.Origin{finding.OriginBoth, finding.OriginRuntime, finding.OriginPreMerge} {
		if n := s.ByLabel[l.Label()]; n > 0 {
			fmt.Fprintf(w, " · %s %d", l.Label(), n)
		}
	}
	fmt.Fprint(w, "\n")
	if len(s.ByRoute) > 0 {
		fmt.Fprintf(w, "How they were found:  ")
		first := true
		for _, k := range finding.RouteOrder {
			if n := s.ByRoute[k]; n > 0 {
				if !first {
					fmt.Fprint(w, " · ")
				}
				fmt.Fprintf(w, "%s %d", finding.RouteName[k], n)
				first = false
			}
		}
		fmt.Fprint(w, "\n")
	}
	fmt.Fprintf(w, "Scans:                 %d\nAgent runs:            %d (%d model requests)\n", s.Scans, s.AgentRuns, s.ModelRequests)
	if cols, names, rows := s.OriginRouteRows(); len(rows) > 0 {
		fmt.Fprintf(w, "\nWhere they came from, and how\n")
		fmt.Fprintf(w, "  %-22s", "")
		for _, n := range names {
			fmt.Fprintf(w, " %14s", n)
		}
		fmt.Fprintf(w, " %10s\n", "total")
		for _, r := range rows {
			fmt.Fprintf(w, "  %-22s", r[0])
			for i := 1; i < len(r)-1; i++ {
				fmt.Fprintf(w, " %14d", r[i])
			}
			fmt.Fprintf(w, " %10d\n", r[len(r)-1])
		}
		_ = cols
		fmt.Fprint(w, "\n")
	}
	if c := s.Cases; c != (Cases{}) {
		fmt.Fprintf(w, "  case 1, rule fix checked:  %d confirmed, %d doubted, %d unsuitable, %d reused from memory\n", c.Confirmed, c.Doubted, c.FixUnsuitable, c.Reused)
		fmt.Fprintf(w, "  cases 2-3, model wrote it: %d draft(s) passed, %d refused\n", c.Drafted, c.DraftsFailed)
		fmt.Fprintf(w, "  case 3, no rule matched:   %d found, %d in shadow, %d dropped as ungrounded\n", c.NewPatterns, c.Shadow, c.Ungrounded)
	}
	fmt.Fprintf(w, "Decisions:             %d accepted, %d rejected\nFix pull requests:     %d opened, %d merged\nChanges:               %d\n", s.Accepted, s.Rejected, s.PRsOpened, s.PRsMerged, s.Changes)
	if len(r.Repos) > 0 {
		fmt.Fprintf(w, "\nBy repository\n")
		for _, x := range r.Repos {
			fmt.Fprintf(w, "  %-28s files %d, %d weak (%s) · functions %d, %d weak (%s) · %d open", x.Repo, x.Files, x.FilesWithFindings, Pct(x.FileWeaknessRate),
				x.Functions, x.FunctionsWithFindings, Pct(x.FunctionWeaknessRate), x.OpenFindings)
			if x.Commit != "" {
				fmt.Fprintf(w, " · commit %.12s", x.Commit)
			}
			if x.IndexedAt != nil {
				fmt.Fprintf(w, " · indexed %s", day(*x.IndexedAt))
			}
			fmt.Fprintln(w)
		}
	}
	if len(r.Files) > 0 {
		fmt.Fprintf(w, "\nFiles with open findings (most first)\n")
		for i, x := range r.Files {
			if i == 25 {
				fmt.Fprintf(w, "  … and %d more (use --format csv --table files)\n", len(r.Files)-25)
				break
			}
			fmt.Fprintf(w, "  %3d  %s %s  %s\n", x.Findings, x.Repo, x.File, strings.Join(x.Checks, ", "))
		}
	}
	if len(r.Scans) > 0 {
		fmt.Fprintf(w, "\nScans\n")
		for i, x := range r.Scans {
			if i == 15 {
				fmt.Fprintf(w, "  … and %d more\n", len(r.Scans)-15)
				break
			}
			fmt.Fprintf(w, "  %s  %-6s %-28s %d findings\n", day(x.At), x.Source, x.Repo, x.Findings)
		}
	}
	if len(r.AgentRuns) > 0 {
		fmt.Fprintf(w, "\nAgent runs\n")
		for i, x := range r.AgentRuns {
			if i == 15 {
				fmt.Fprintf(w, "  … and %d more\n", len(r.AgentRuns)-15)
				break
			}
			fmt.Fprintf(w, "  %s  %-5s %-20s %s: %d requests, %d confirmed, %d doubted, %d drafted, %d new\n", day(x.At), x.Mode, x.Repo, x.Provider, x.Requests, x.Confirmed, x.Doubted, x.Drafted, x.NewPatterns)
		}
	}
	if len(r.Activity) > 0 {
		fmt.Fprintf(w, "\nDecisions and changes\n")
		for i, x := range r.Activity {
			if i == 25 {
				fmt.Fprintf(w, "  … and %d more (use --format csv --table activity)\n", len(r.Activity)-25)
				break
			}
			fmt.Fprintf(w, "  %s  %-16s %-12s %s\n", day(x.At), x.Kind, x.Actor, x.What)
		}
	}
}

// ParseSince reads "30d", "12h", "2w" or a date (YYYY-MM-DD).
func ParseSince(s string, now time.Time) (time.Time, error) {
	if s == "" {
		s = "30d"
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if len(s) > 1 {
		n, err := strconv.Atoi(s[:len(s)-1])
		if err == nil && n > 0 {
			switch s[len(s)-1] {
			case 'h':
				return now.Add(-time.Duration(n) * time.Hour), nil
			case 'd':
				return now.AddDate(0, 0, -n), nil
			case 'w':
				return now.AddDate(0, 0, -7*n), nil
			}
		}
	}
	return time.Time{}, fmt.Errorf("--since wants 30d, 12h, 2w or a date like 2026-11-01, got %q", s)
}

// Only narrows a report to one repository: the tables keep that
// repository's rows and the figures are its own, so a reader is never shown
// a total for everything under the name of one repository. An unknown name
// gives an empty report rather than the whole one.
//
// Rows that belong to no repository — a setting changed, a rule edited —
// are kept out, because they are not that repository's history. The counts
// come from the per-repository tallies made while building, so they add up
// without re-deriving anything from the rows.
func (r Report) Only(repo string) Report {
	if repo == "" {
		return r
	}
	out := Report{GeneratedAt: r.GeneratedAt, Since: r.Since, Until: r.Until}
	var rp *Repo
	for i := range r.Repos {
		if r.Repos[i].Repo == repo {
			rp = &r.Repos[i]
			out.Repos = []Repo{r.Repos[i]}
			break
		}
	}
	for _, f := range r.Files {
		if f.Repo == repo {
			out.Files = append(out.Files, f)
		}
	}
	for _, x := range r.Scans {
		if x.Repo == repo {
			out.Scans = append(out.Scans, x)
		}
	}
	for _, x := range r.AgentRuns {
		if x.Repo == repo {
			out.AgentRuns = append(out.AgentRuns, x)
		}
	}
	for _, x := range r.Activity {
		if x.Repo == repo {
			out.Activity = append(out.Activity, x)
		}
	}
	out.Summary = Summary{ByLabel: map[string]int{}, ByRoute: map[string]int{}, OriginRoute: map[string]int{}}
	if rp == nil {
		return out
	}
	out.Summary = Summary{
		Repos: 1, Files: rp.Files, FilesWithFindings: rp.FilesWithFindings, FileWeaknessRate: rp.FileWeaknessRate,
		Functions: rp.Functions, FunctionsWithFindings: rp.FunctionsWithFindings, FunctionWeaknessRate: rp.FunctionWeaknessRate,
		OpenFindings: rp.OpenFindings, ByLabel: rp.ByLabel, ByRoute: rp.ByRoute, OriginRoute: rp.OriginRoute,
		Scans: rp.Scans, AgentRuns: rp.AgentRuns, ModelRequests: rp.ModelRequests,
		Accepted: rp.Accepted, Rejected: rp.Rejected, PRsOpened: rp.PRsOpened, PRsMerged: rp.PRsMerged, Changes: rp.Changes,
	}
	// The cases are re-totalled from this repository's own runs, so the
	// figures belong to the repository being read about.
	for _, x := range out.AgentRuns {
		c := &out.Summary.Cases
		c.Confirmed += x.Confirmed
		c.Doubted += x.Doubted
		c.FixUnsuitable += x.FixUnsuitable
		c.Reused += x.Reused
		c.Drafted += x.Drafted
		c.DraftsFailed += x.DraftsFailed
		c.NewPatterns += x.NewPatterns
		c.Shadow += x.Shadow
		c.Ungrounded += x.Ungrounded
	}
	return out
}

// RepoCounts is the open findings per repository, for a repository picker.
func (r Report) RepoCounts() map[string]int {
	out := map[string]int{}
	for _, x := range r.Repos {
		out[x.Repo] = x.OpenFindings
	}
	return out
}

// OriginRouteRows lays the origin-and-route cross out as a table: one row
// per origin, one column per route, in the fixed orders, leaving out a
// route nothing took. It is what the audit page and the text report both
// print, so they cannot disagree.
func (s Summary) OriginRouteRows() (cols []string, names []string, rows [][]any) {
	for _, k := range finding.RouteOrder {
		used := false
		for _, o := range []finding.Origin{finding.OriginBoth, finding.OriginRuntime, finding.OriginPreMerge} {
			used = used || s.OriginRoute[o.Label()+"/"+k] > 0
		}
		if used {
			cols = append(cols, k)
			names = append(names, finding.RouteName[k])
		}
	}
	for _, o := range []finding.Origin{finding.OriginBoth, finding.OriginRuntime, finding.OriginPreMerge} {
		total := 0
		cells := make([]any, 0, len(cols))
		for _, k := range cols {
			n := s.OriginRoute[o.Label()+"/"+k]
			total += n
			cells = append(cells, n)
		}
		if total == 0 {
			continue
		}
		rows = append(rows, append([]any{o.Label()}, append(cells, total)...))
	}
	return cols, names, rows
}
