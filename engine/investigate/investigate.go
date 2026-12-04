// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package investigate traces each runtime signal to the code most likely
// causing it and routes it through the same rules and fix logic as
// pre-merge.
//
// Pre-merge is proactive; runtime is reactive, and the cause of what
// production shows can be anywhere in the code. So the investigation does
// not stop at the function a signal is linked to, nor at pre-merge checks
// paired with it:
//
//  1. clues: the places the production data points at (the subject's link,
//     exceptions by stack frame, outbound calls, error logs), gathered when
//     the signal fired;
//  2. changes: functions that differ from the previous deploy's index;
//  3. suspects: functions scored by the clues that point at them, followed
//     down the call graph (the score halves per hop) and raised when the
//     function changed since the previous deploy;
//  4. rules: every rule finding in a suspect is considered. Only a related
//     one can be the cause: paired with the signal in the rules, in a
//     category the signal's category investigates, in the signal's own
//     error-code family, or flagging calls to the kind of dependency that is
//     failing (an unrelated rule in the same code must not
//     take a production problem it cannot fix). The best related candidates
//     (at most three) take the signal's evidence and become Pre-merge +
//     Runtime, keeping their own fix route. Unrelated findings in the
//     suspects are listed on the signal under "also in this code".
//
// A signal no related rule finding explains stays Runtime with its suspects
// and written guidance; model assist may then investigate it (case 3).
// Everything here is deterministic: the same data gives the same result.
package investigate

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/correlate"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Tuning. Changing these changes rankings, so tests pin them.
const (
	// Hop scales a suspect's score per call-graph hop from a clue.
	Hop = 0.5
	// MaxDepth is how far down the call graph suspects are followed.
	MaxDepth = 3
	// Changed raises the score of a function changed since the previous
	// deploy; ChangedPostDeploy is used for post-deploy signals (R12).
	Changed           = 1.5
	ChangedPostDeploy = 2.0
	// DependencyCall raises the score of a function that itself calls the
	// kind of dependency a signal shows failing.
	DependencyCall = 2.5
	// Threshold is the lowest score a rule finding needs to be taken as a
	// signal's cause.
	Threshold = 0.3
	// MaxCauses is how many rule findings one signal may be routed to.
	MaxCauses = 3
	// MaxSuspects is how many suspects a finding lists.
	MaxSuspects = 5
)

// Relevance of a rule finding to a signal, before the suspect's score.
const (
	RelPaired     = 1.0 // paired in the rules (pairs_with, error-code halves)
	RelCategory   = 0.8 // its category explains the signal's (investigates)
	RelDependency = 0.8 // flags calls to the kind of dependency failing
	// RelAny is an unrelated check in the code production points at. It is
	// never taken as the cause; it is listed under "also in this code".
	RelAny = 0.5
	// MaxAlso is how many unrelated findings a signal lists.
	MaxAlso = 3
)

// Indexes returns the index a repository runs at a commit and the index of
// the deploy before it. Either may be nil.
type Indexes func(repo, commit string) (cur, prev *indexer.Index)

// Input is what an investigation works on.
type Input struct {
	// Findings are the correlated findings (correlate.Join): rule findings
	// and the runtime findings no paired rule finding absorbed.
	Findings []finding.Finding
	Checks   map[string]*rules.Check
	// Categories are the loaded categories by id; runtime categories list
	// the pre-merge categories they investigate.
	Categories map[string]rules.Category
	Indexes    Indexes
}

// Run investigates every runtime finding and returns the findings with the
// signals routed to their causes, ranked.
func Run(in Input) []finding.Finding {
	out := append([]finding.Finding(nil), in.Findings...)
	var keep []bool
	for range out {
		keep = append(keep, true)
	}
	views := map[string]*view{}
	for i := range out {
		r := out[i]
		if r.Origin != finding.OriginRuntime || r.AISuggested() {
			continue
		}
		repo, commit := where(r)
		if repo == "" && r.Location.File == "" {
			continue
		}
		k := repo + "\x00" + commit
		v, ok := views[k]
		if !ok {
			var cur, prev *indexer.Index
			if in.Indexes != nil {
				cur, prev = in.Indexes(repo, commit)
			}
			v = newView(cur, prev)
			views[k] = v
		}
		postDeploy := r.Category == "R12"
		sus := v.suspects(clues(r), postDeploy, signalDependencies(r))
		inv := &finding.Investigation{}
		if r.Investigation != nil {
			*inv = *r.Investigation
		}
		inv.Changes = v.changesText(repo)
		inv.Suspects = top(sus, MaxSuspects)
		causes, also := candidates(out, keep, i, repo, sus, v, r, in)
		if len(causes) == 0 {
			inv.AlsoHere = also
			r.Investigation = inv
			explainUnmatched(&r, len(sus))
			out[i] = r
			continue
		}
		for n, c := range causes {
			route(&out[c.idx], r, inv, c, n+1, len(causes))
		}
		keep[i] = false
	}
	res := out[:0]
	for i, f := range out {
		if keep[i] {
			res = append(res, f)
		}
	}
	for i := range res {
		res[i].Reasoning.Ranking = correlate.Ranking(res[i])
	}
	correlate.Sort(res)
	return res
}

// where is the repository and commit a runtime finding's code is in.
func where(r finding.Finding) (repo, commit string) {
	if r.Location.Repo != "" {
		return r.Location.Repo, r.Location.Commit
	}
	if r.Investigation != nil {
		for _, c := range r.Investigation.Clues {
			if c.Repo != "" {
				return c.Repo, c.Commit
			}
		}
	}
	return "", ""
}

// clues are a runtime finding's clues; a finding linked to code but stored
// before clues existed gets one from its link.
func clues(r finding.Finding) []finding.Clue {
	if r.Investigation != nil && len(r.Investigation.Clues) > 0 {
		return r.Investigation.Clues
	}
	if r.Location.File == "" {
		return nil
	}
	w := 0.7
	if len(r.Evidence) > 0 && r.Evidence[0].Confidence > 0 {
		w = r.Evidence[0].Confidence
	}
	return []finding.Clue{{Kind: finding.ClueLinked, File: r.Location.File, Line: r.Location.StartLine, Symbol: r.Location.Symbol,
		Weight: w, Detail: "where the signal is linked to code"}}
}

// suspect is a scored function.
type suspect struct {
	fn    *fnInfo
	key   string
	score float64
	why   []string
	seen  map[string]bool
}

func (s *suspect) add(w float64, why string) {
	s.score += w
	if !s.seen[why] && len(s.why) < 4 {
		s.seen[why] = true
		s.why = append(s.why, why)
	}
}

// suspects scores functions by the clues pointing at them, then normalises
// the scores so the strongest suspect is 1.
func (v *view) suspects(cs []finding.Clue, postDeploy bool, deps []string) []*suspect {
	by := map[string]*suspect{}
	get := func(fn *fnInfo, key string) *suspect {
		s := by[key]
		if s == nil {
			s = &suspect{fn: fn, key: key, seen: map[string]bool{}}
			by[key] = s
		}
		return s
	}
	if postDeploy {
		n := 0
		for _, key := range v.changedKeys() {
			if n == 10 {
				break
			}
			cs = append(cs, finding.Clue{Kind: finding.ClueChanged, File: v.fns[key].file, Symbol: v.fns[key].symbol, Line: v.fns[key].line,
				Weight: 0.5, Detail: "changed in the last deploy"})
			n++
		}
	}
	for _, c := range cs {
		fn, key := v.locate(c.File, c.Line, c.Symbol)
		get(fn, key).add(c.Weight, c.Detail)
		if fn == nil {
			continue
		}
		// Down the call graph: the cause is often in what the code calls.
		best := map[string]float64{}
		type hop struct {
			key   string
			depth int
		}
		queue := []hop{{key, 0}}
		for len(queue) > 0 {
			h := queue[0]
			queue = queue[1:]
			if h.depth == MaxDepth {
				continue
			}
			for _, ck := range v.fns[h.key].calls {
				callee := v.fns[ck]
				if callee == nil || ck == key {
					continue
				}
				w := c.Weight * math.Pow(Hop, float64(h.depth+1))
				if w <= best[ck] {
					continue
				}
				best[ck] = w
				queue = append(queue, hop{ck, h.depth + 1})
			}
		}
		for ck, w := range best {
			get(v.fns[ck], ck).add(w, fmt.Sprintf("called from %s, which %s", fn.symbol, verbOf(c)))
		}
	}
	mult := Changed
	if postDeploy {
		mult = ChangedPostDeploy
	}
	var out []*suspect
	for _, s := range by {
		// The code that makes the kind of call production shows failing (a
		// database error: the function running the query) is the likelier
		// cause than the handler above it or a helper beside it.
		if s.fn != nil {
			for _, d := range deps {
				if s.fn.kinds[d] {
					s.score *= DependencyCall
					s.add(0, "makes the "+d+" calls production shows failing")
					break
				}
			}
		}
		if v.changed[s.key] {
			s.score *= mult
			s.add(0, "changed since the previous deploy ("+short(v.prevCommit)+")")
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].key < out[j].key
	})
	if len(out) > 0 && out[0].score > 0 {
		max := out[0].score
		for _, s := range out {
			s.score = math.Round(s.score/max*100) / 100
		}
	}
	return out
}

// verbOf is a clue's detail as a verb phrase ("raised …", "calls …").
func verbOf(c finding.Clue) string {
	d := c.Detail
	if strings.HasPrefix(d, "where ") {
		return "handles " + strings.TrimPrefix(strings.TrimSuffix(d, " is handled"), "where ")
	}
	return d
}

func top(ss []*suspect, n int) []finding.Suspect {
	var out []finding.Suspect
	for _, s := range ss {
		if len(out) == n {
			break
		}
		f := finding.Suspect{Score: s.score, Why: s.why}
		if s.fn != nil {
			f.File, f.Line, f.Symbol = s.fn.file, s.fn.line, s.fn.symbol
		} else {
			f.File, f.Symbol = splitKey(s.key)
		}
		out = append(out, f)
	}
	return out
}

// cause is a rule finding taken as a signal's cause.
type cause struct {
	idx       int
	score     float64
	suspect   *suspect
	relevance string
}

// candidates ranks the rule findings in suspect functions as causes.
// candidates are the related rule findings that can be the signal's cause,
// best first, and the unrelated ones in the same suspects (listed, never
// routed).
func candidates(fs []finding.Finding, keep []bool, self int, repo string, sus []*suspect, v *view, r finding.Finding, in Input) ([]cause, []finding.AlsoHere) {
	byKey := map[string]*suspect{}
	for _, s := range sus {
		byKey[s.key] = s
	}
	var out, unrelated []cause
	for i, f := range fs {
		if i == self || !keep[i] || f.Origin == finding.OriginRuntime || f.Location.Branch != "" || f.Location.File == "" {
			continue
		}
		if repo != "" && f.Location.Repo != "" && !strings.EqualFold(strings.TrimSuffix(f.Location.Repo, ".git"), strings.TrimSuffix(repo, ".git")) {
			continue
		}
		_, key := v.locate(f.Location.File, f.Location.StartLine, f.Location.Symbol)
		s := byKey[key]
		if s == nil {
			continue
		}
		rel, why := relevance(f, r, in)
		score := math.Round(s.score*rel*100) / 100
		if score < Threshold {
			continue
		}
		c := cause{idx: i, score: score, suspect: s, relevance: why}
		if rel == RelAny {
			unrelated = append(unrelated, c)
			continue
		}
		out = append(out, c)
	}
	byScore := func(cs []cause) {
		sort.SliceStable(cs, func(a, b int) bool {
			if cs[a].score != cs[b].score {
				return cs[a].score > cs[b].score
			}
			return fs[cs[a].idx].Weight > fs[cs[b].idx].Weight
		})
	}
	byScore(out)
	byScore(unrelated)
	if len(out) > MaxCauses {
		out = out[:MaxCauses]
	}
	var also []finding.AlsoHere
	for _, c := range unrelated {
		if len(also) == MaxAlso {
			break
		}
		f := fs[c.idx]
		also = append(also, finding.AlsoHere{FindingID: f.ID, CheckID: f.CheckID, File: f.Location.File, Line: f.Location.StartLine, Symbol: f.Location.Symbol})
	}
	return out, also
}

// relevance is how well a rule finding's check explains a signal. RelAny
// means it does not: such a finding is never the signal's cause.
func relevance(f, r finding.Finding, in Input) (float64, string) {
	if correlate.Paired(f.CheckID, r.CheckID, in.Checks) {
		return RelPaired, "its check is paired with " + r.CheckID + " in the rules"
	}
	if f.Category != "" && f.Category == r.Category && strings.HasPrefix(r.Category, "E") {
		return RelCategory, fmt.Sprintf("it handles the same %s error codes production shows failing", r.Category)
	}
	inv := []string(nil)
	if c, ok := in.Categories[r.Category]; ok {
		inv = c.Investigates
	}
	// A signal may narrow its category's list (rules: investigates).
	if c := in.Checks[r.CheckID]; c != nil && len(c.Investigates) > 0 {
		inv = c.Investigates
	}
	for _, id := range inv {
		if id == f.Category {
			return RelCategory, fmt.Sprintf("category %s problems commonly cause %s signals", f.Category, r.Category)
		}
	}
	// An error code names its causes precisely through its family's list: a
	// rule that merely touches the same kind of dependency is not one.
	if strings.HasPrefix(r.Category, "E") {
		return RelAny, "a rule matched code the production data points at"
	}
	for _, dep := range signalDependencies(r) {
		for _, d := range f.Dependencies {
			if d == dep {
				return RelDependency, "it flags the " + d + " calls production shows failing"
			}
		}
	}
	return RelAny, "a rule matched code the production data points at"
}

// familyKinds are the dependency kinds an error-code family or a runtime
// category is about, for signals whose evidence does not name one (a
// database error on an operation the instrumentation did not label).
var familyKinds = map[string]string{
	"E01": correlate.KindHTTP, "E02": correlate.KindHTTP, "E03": correlate.KindHTTP, "E04": correlate.KindHTTP,
	"E05": correlate.KindRPC, "E06": correlate.KindDB, "E07": correlate.KindDB, "E08": correlate.KindCache,
	"E09": correlate.KindMessaging, "E10": correlate.KindMessaging, "E18": correlate.KindGenAI,
	"R08": correlate.KindDB, "R09": correlate.KindMessaging, "R10": correlate.KindCache,
}

// signalDependencies are the kinds of dependency a signal is about: those its
// evidence names, else its family's.
func signalDependencies(r finding.Finding) []string {
	var out []string
	for _, e := range r.Evidence {
		if e.Dependency != "" {
			out = append(out, e.Dependency)
		}
	}
	if len(out) == 0 {
		if k := familyKinds[r.Category]; k != "" {
			out = append(out, k)
		}
	}
	return out
}

// route gives a rule finding the signal's evidence and says why its code is
// taken as the cause.
func route(f *finding.Finding, r finding.Finding, inv *finding.Investigation, c cause, rank, of int) {
	why := strings.Join(c.suspect.why, "; ")
	subject := r.CheckID
	if len(r.Evidence) > 0 && r.Evidence[0].Subject != "" {
		subject = r.CheckID + " on " + r.Evidence[0].Subject
	}
	f.Origin = finding.OriginBoth
	for _, e := range r.Evidence {
		e.LinkDetail = "runtime investigation: " + why
		e.Confidence = math.Round(e.Confidence*c.suspect.score*100) / 100
		if e.Confidence == 0 {
			e.Confidence = c.suspect.score
		}
		f.Evidence = append(append([]finding.Evidence{}, f.Evidence...), e)
	}
	f.Reasoning.WhatMatched = append(append([]string{}, f.Reasoning.WhatMatched...),
		fmt.Sprintf("production signal %s points here: %s (cause %d of %d, score %.2f; %s)", subject, why, rank, of, c.score, c.relevance))
	ni := &finding.Investigation{}
	if f.Investigation != nil {
		*ni = *f.Investigation
	}
	ni.Signals = append(append([]string{}, ni.Signals...), r.CheckID)
	// The cause, evidence and suspects shown are one signal's, so they agree:
	// the signal this finding is the best cause of, else the first routed.
	if ni.Cause == "" || (rank == 1 && !strings.HasPrefix(ni.Cause, "Cause 1 ")) {
		ni.Cause = fmt.Sprintf("Cause %d of %d for %s: %s. Ranked by the production evidence pointing at this function (score %.2f) and how well the rule explains the signal (%s).",
			rank, of, subject, why, c.score, c.relevance)
		ni.Clues, ni.Suspects, ni.Changes = inv.Clues, inv.Suspects, inv.Changes
	}
	f.Investigation = ni
}

// explainUnmatched gives a runtime finding no rule finding explains its
// written guidance, so it is clear there is no rule fix and why.
func explainUnmatched(r *finding.Finding, suspects int) {
	if suspects == 0 {
		return
	}
	msg := fmt.Sprintf("runtime investigation: %d suspect function(s); no rule matched them", suspects)
	if r.Investigation != nil && len(r.Investigation.AlsoHere) > 0 {
		msg = fmt.Sprintf("runtime investigation: %d suspect function(s); no related rule matched them (%d unrelated finding(s) in the same code are listed, not taken as the cause)", suspects, len(r.Investigation.AlsoHere))
	}
	r.Reasoning.WhatMatched = append(append([]string{}, r.Reasoning.WhatMatched...), msg)
	if r.Fix != nil {
		return
	}
	r.Fix = &finding.Fix{Kind: finding.FixGuidance, Guidance: r.Reasoning.WhyThisFix,
		NoDropIn: "no rule matched the code this signal points at; the likely causes are listed under Suspects"}
}

// fnInfo is a function in the index.
type fnInfo struct {
	file, symbol string
	line, end    int
	calls        []string        // keys of the functions it calls in this index
	kinds        map[string]bool // kinds of dependency it calls directly (db, cache, http…)
	sig          string          // a fingerprint of its body's facts, for changes
}

// view is an index arranged for investigation.
type view struct {
	fns        map[string]*fnInfo
	byFile     map[string][]*fnInfo
	changed    map[string]bool
	prevCommit string
	hasPrev    bool
}

func fnKey(file, symbol string) string { return file + ":" + symbol }

func splitKey(k string) (file, symbol string) {
	if i := strings.LastIndex(k, ":"); i >= 0 {
		return k[:i], k[i+1:]
	}
	return k, ""
}

func newView(cur, prev *indexer.Index) *view {
	v := &view{fns: map[string]*fnInfo{}, byFile: map[string][]*fnInfo{}, changed: map[string]bool{}}
	if cur == nil {
		return v
	}
	v.fns, v.byFile = functions(cur)
	if prev == nil {
		return v
	}
	v.hasPrev, v.prevCommit = true, prev.Commit
	old, _ := functions(prev)
	sha := map[string]string{}
	for _, f := range prev.Files {
		sha[f.Path] = f.SHA256
	}
	curSHA := map[string]string{}
	for _, f := range cur.Files {
		curSHA[f.Path] = f.SHA256
	}
	for k, fn := range v.fns {
		if s, ok := sha[fn.file]; ok && s != "" && s == curSHA[fn.file] {
			continue
		}
		if o := old[k]; o == nil || o.sig != fn.sig {
			v.changed[k] = true
		}
	}
	return v
}

// functions lists an index's functions with their local calls and a
// fingerprint of the facts inside them (line numbers left out, so code moved
// by an edit above it is not counted as changed).
func functions(idx *indexer.Index) (map[string]*fnInfo, map[string][]*fnInfo) {
	fns := map[string]*fnInfo{}
	byFile := map[string][]*fnInfo{}
	for i := range idx.Files {
		f := &idx.Files[i]
		var own []*fnInfo
		for j := range f.Sites {
			s := &f.Sites[j]
			if s.Kind != indexer.SiteFunction {
				continue
			}
			sym := s.Symbol
			if q, _ := s.Facts["qualname"].(string); q != "" {
				sym = q
			}
			fn := &fnInfo{file: f.Path, symbol: sym, line: s.Line, end: s.EndLine}
			if cl, ok := s.Facts["calls_local"].([]any); ok {
				for _, c := range cl {
					if cs, ok := c.(string); ok {
						fn.calls = append(fn.calls, cs)
					}
				}
			}
			fns[fnKey(f.Path, sym)] = fn
			own = append(own, fn)
		}
		for _, fn := range own {
			var parts []string
			parts = append(parts, fmt.Sprint(fn.end-fn.line))
			for j := range f.Sites {
				s := &f.Sites[j]
				if s.Kind == indexer.SiteFunction || s.Line < fn.line || s.Line > fn.end {
					continue
				}
				parts = append(parts, s.Kind+"="+fmt.Sprint(s.Facts["callee"], s.Facts["kind"], s.Facts["message"], s.Facts["verb"]))
				if s.Kind == indexer.SiteCall {
					if k := correlate.CalleeKind(fmt.Sprint(s.Facts["callee"])); k != "" {
						if fn.kinds == nil {
							fn.kinds = map[string]bool{}
						}
						fn.kinds[k] = true
					}
				}
			}
			fn.sig = strings.Join(parts, "|")
		}
		sort.Slice(own, func(a, b int) bool { return own[a].end-own[a].line < own[b].end-own[b].line })
		byFile[f.Path] = own
	}
	return fns, byFile
}

// locate finds the function holding a code location: by name when it is
// known, else the innermost function around the line. The key identifies
// the location even when the index does not hold it.
func (v *view) locate(file string, line int, symbol string) (*fnInfo, string) {
	if symbol != "" {
		if fn := v.fns[fnKey(file, symbol)]; fn != nil {
			return fn, fnKey(file, symbol)
		}
	}
	for _, fn := range v.byFile[file] { // innermost first
		if line >= fn.line && line <= fn.end {
			return fn, fnKey(file, fn.symbol)
		}
	}
	if symbol != "" {
		return nil, fnKey(file, symbol)
	}
	return nil, fmt.Sprintf("%s:%d", file, line)
}

func (v *view) changedKeys() []string {
	var out []string
	for k := range v.changed {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (v *view) changesText(repo string) string {
	if len(v.fns) == 0 {
		return ""
	}
	if !v.hasPrev {
		return "No earlier index of " + firstNonEmpty(repo, "this repository") + " to compare with, so changes since the previous deploy were not checked."
	}
	return fmt.Sprintf("%d function(s) changed since the previous deploy (%s).", len(v.changed), short(v.prevCommit))
}

func short(c string) string {
	if c == "" {
		return "an earlier index"
	}
	if len(c) > 7 {
		return c[:7]
	}
	return c
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
