// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package agentmem

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Digest summarises the agent's work over a period.
type Digest struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
	Runs  int       `json:"runs"`
	RunCounts
	// Reactions to findings the model touched, and to all findings.
	Accepted       int            `json:"accepted"`
	Rejected       int            `json:"rejected"`
	RejectReasons  map[string]int `json:"reject_reasons,omitempty"`
	AIDraftsShown  int            `json:"ai_drafts_shown"`
	AIDraftsTaken  int            `json:"ai_drafts_accepted"`
	TopPatterns    []Pattern      `json:"top_patterns,omitempty"`
	ProposeReady   []string       `json:"propose_ready,omitempty"` // pattern keys `rules propose` would turn into rules
	FixSourceStats map[string]int `json:"fix_sources,omitempty"`
}

// ProposeMinAccepted is how many accepted findings a pattern needs before
// `rules propose` offers it.
const ProposeMinAccepted = 2

// BuildDigest summarises entries and reactions since a time.
func BuildDigest(es []Entry, reactions []Reaction, since, until time.Time) Digest {
	d := Digest{Since: since, Until: until, RejectReasons: map[string]int{}, FixSourceStats: map[string]int{}}
	var in []Entry
	touched := map[string]string{} // finding id -> fix source
	for _, e := range es {
		if e.At.Before(since) || e.At.After(until) {
			continue
		}
		in = append(in, e)
		switch e.Kind {
		case KindRun:
			if e.Run == nil {
				continue
			}
			d.Runs++
			r := e.Run
			d.Provider = r.Provider
			d.Confirmed += r.Confirmed
			d.Doubted += r.Doubted
			d.FixUnsuitable += r.FixUnsuitable
			d.FixesDrafted += r.FixesDrafted
			d.DraftsFailed += r.DraftsFailed
			d.NewPatterns += r.NewPatterns
			d.Shadow += r.Shadow
			d.Ungrounded += r.Ungrounded
			d.Reused += r.Reused
			d.Requests += r.Requests
			d.Tokens += r.Tokens
		case KindFinding, KindSuggestion:
			if e.FixSource != "" && e.DraftOK {
				touched[e.FindingID] = e.FixSource
				d.FixSourceStats[e.FixSource]++
			}
		}
	}
	d.AIDraftsShown = len(touched)
	var inReacts []Reaction
	for _, r := range reactions {
		if r.At.Before(since) || r.At.After(until) {
			continue
		}
		inReacts = append(inReacts, r)
		switch r.Reaction {
		case "accepted":
			d.Accepted++
			if _, ok := touched[r.FindingID]; ok {
				d.AIDraftsTaken++
			}
		case "rejected":
			d.Rejected++
			if r.Reason != "" {
				d.RejectReasons[r.Reason]++
			}
		}
	}
	pats := NewIndex(in).Patterns(inReacts)
	if len(pats) > 5 {
		pats = pats[:5]
	}
	d.TopPatterns = pats
	for _, p := range NewIndex(es).Patterns(reactions) {
		if p.Accepted >= ProposeMinAccepted {
			d.ProposeReady = append(d.ProposeReady, p.Key)
		}
	}
	return d
}

// Text writes the digest for people.
func (d Digest) Text(w io.Writer) {
	fmt.Fprintf(w, "Agent digest %s – %s\n", d.Since.Format("2006-01-02"), d.Until.Format("2006-01-02"))
	if d.Runs == 0 && d.Accepted == 0 && d.Rejected == 0 {
		fmt.Fprintln(w, "No model assist runs in this period.")
		return
	}
	fmt.Fprintf(w, "  runs: %d (model %s), %d requests, about %d tokens\n", d.Runs, firstOr(d.Provider, "—"), d.Requests, d.Tokens)
	fmt.Fprintf(w, "  rule findings: %d confirmed, %d doubted, %d with an unsuitable template fix, %d verdicts reused from memory\n", d.Confirmed, d.Doubted, d.FixUnsuitable, d.Reused)
	fmt.Fprintf(w, "  drafts: %d passed verification, %d failed; %d of %d AI-drafted fixes accepted\n", d.FixesDrafted, d.DraftsFailed, d.AIDraftsTaken, d.AIDraftsShown)
	fmt.Fprintf(w, "  new patterns: %d (%d in shadow, %d dropped as ungrounded)\n", d.NewPatterns, d.Shadow, d.Ungrounded)
	fmt.Fprintf(w, "  reactions: %d accepted, %d rejected", d.Accepted, d.Rejected)
	if len(d.RejectReasons) > 0 {
		var parts []string
		for k, v := range d.RejectReasons {
			parts = append(parts, fmt.Sprintf("%s %d", k, v))
		}
		sort.Strings(parts)
		fmt.Fprintf(w, " (%s)", strings.Join(parts, ", "))
	}
	fmt.Fprintln(w)
	for _, p := range d.TopPatterns {
		fmt.Fprintf(w, "  pattern %q (category %s): seen %d time(s) in %d repo(s), %d accepted, %d rejected\n", p.Title, p.Category, p.Count, p.Repos, p.Accepted, p.Rejected)
	}
	if len(d.ProposeReady) > 0 {
		fmt.Fprintf(w, "  %d pattern(s) accepted often enough to become candidate rules: run `rules propose`\n", len(d.ProposeReady))
	}
}

func firstOr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
