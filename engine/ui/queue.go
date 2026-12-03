// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The "Rejected findings → your rules" queue: rejected findings whose
// reason says the rule or its fix was wrong, not yet turned into a
// contribution. Nothing is sent from here; each row opens the review page.

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
)

// QueueItem is one rejected finding ready to contribute.
type QueueItem struct {
	FindingID string    `json:"finding_id"`
	CheckID   string    `json:"check_id"`
	Name      string    `json:"name,omitempty"`
	Repo      string    `json:"repo,omitempty"`
	File      string    `json:"file,omitempty"`
	Line      int       `json:"line,omitempty"`
	Symbol    string    `json:"symbol,omitempty"`
	Reason    string    `json:"reason"`
	Note      string    `json:"note,omitempty"`
	By        string    `json:"by,omitempty"`
	At        time.Time `json:"at"`
	// Kind is what it becomes: negative-example or precision-report.
	Kind string `json:"kind"`
	// Route is the finding's group (finding.Route*), as recorded when the
	// decision was made where known.
	Route string `json:"route,omitempty"`
}

// Contributable reports whether a reject reason makes a useful contribution.
func Contributable(reason string) bool {
	switch reason {
	case "false-positive", "fix-wrong", "not-applicable", "handled-elsewhere":
		return true
	}
	return false
}

// ContributionKind is what a rejected finding becomes.
func ContributionKind(reason string) string {
	if reason == "fix-wrong" {
		return "precision-report"
	}
	return "negative-example"
}

// ModelKind is what an accepted finding the model produced becomes: a
// pattern no rule matched is a candidate rule, and a fix the model wrote
// where the check had none is a fix template worth writing.
func ModelKind(f finding.Finding) string {
	switch finding.RouteOf(f).Key {
	case finding.RouteModelFound:
		return "candidate-rule"
	case finding.RouteModelFix:
		return "fix-template"
	}
	return ""
}

// BuildModelQueue lists what the model found or wrote and a person then
// accepted, ready to offer upstream: a pattern no rule matched (case 3) can
// become a candidate rule, and a fix the model wrote where the check had
// none (case 2) is the evidence for writing that template. Accepting is the
// filter: a draft nobody took is not worth sending anyone.
func BuildModelQueue(accepted []book.Item, done []Contribution) []QueueItem {
	sent := map[string]bool{}
	for _, c := range done {
		if id, ok := strings.CutPrefix(c.Source, "finding:"); ok {
			sent[id] = true
		}
	}
	out := []QueueItem{}
	for _, it := range accepted {
		kind := ModelKind(it.Finding)
		if kind == "" || sent[it.ID] {
			continue
		}
		r := it.Reaction
		if r == nil || r.Reaction != graph.ReactionAccepted {
			continue
		}
		by := r.Source
		if _, who, ok := strings.Cut(by, ":"); ok {
			by = who
		}
		name := it.Name
		if name == "" {
			name = it.Title
		}
		out = append(out, QueueItem{FindingID: it.ID, CheckID: it.CheckID, Name: name, Repo: it.Location.Repo, File: it.Location.File,
			Line: it.Location.StartLine, Symbol: it.Location.Symbol, Reason: "accepted", By: by, At: r.At, Kind: kind, Route: finding.RouteOf(it.Finding).Key})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// BuildQueue lists rejected items not yet contributed, newest first.
func BuildQueue(rejected []book.Item, done []Contribution) []QueueItem {
	sent := map[string]bool{}
	for _, c := range done {
		if id, ok := strings.CutPrefix(c.Source, "finding:"); ok {
			sent[id] = true
		}
	}
	out := []QueueItem{}
	for _, it := range rejected {
		r := it.Reaction
		if r == nil || r.Reaction != graph.ReactionRejected || !Contributable(r.Reason) || sent[it.ID] {
			continue
		}
		by := r.Source
		if _, who, ok := strings.Cut(by, ":"); ok {
			by = who
		}
		out = append(out, QueueItem{FindingID: it.ID, CheckID: it.CheckID, Name: it.Name, Repo: it.Location.Repo, File: it.Location.File,
			Line: it.Location.StartLine, Symbol: it.Location.Symbol, Reason: r.Reason, Note: r.Note, By: by, At: r.At, Kind: ContributionKind(r.Reason),
			Route: finding.RouteOf(it.Finding).Key})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

func (s *server) queue(r *http.Request) []QueueItem {
	if s.cfg.Recs == nil || s.cfg.Console == nil {
		return []QueueItem{}
	}
	items, _ := s.cfg.Recs.List(r.Context(), book.Filter{View: "rejected"})
	out := BuildQueue(items, s.cfg.Console.Contributions())
	// The group recorded with the decision wins: a model's draft is on a
	// finding only while the run that made it is in memory, so the finding
	// read back later may no longer say Tomosu Agent wrote its fix.
	if len(out) > 0 {
		recorded := map[string]string{}
		es, _ := s.cfg.Console.Events(events.Filter{Kinds: []string{events.KindReaction}, Limit: 2000})
		for _, e := range es {
			if id, rt := str(e.Data, "finding_id"), str(e.Data, "route"); e.Label == string(graph.ReactionRejected) && id != "" && rt != "" {
				if _, seen := recorded[id]; !seen {
					recorded[id] = rt
				}
			}
		}
		for i := range out {
			if rt, ok := recorded[out[i].FindingID]; ok {
				out[i].Route = rt
			}
		}
	}
	return out
}

// byKind splits contribution rows by what they become.
func byKind(items []QueueItem, kind string) []QueueItem {
	out := []QueueItem{}
	for _, q := range items {
		if q.Kind == kind {
			out = append(out, q)
		}
	}
	return out
}

// modelQueue is what the model found or wrote and someone accepted.
//
// A model's draft lives on a finding only while the run that made it is in
// memory, so an accepted finding read back later no longer says the model
// wrote its fix. The decision itself does say so — the route is recorded
// with the reaction — so the queue is built from the findings where it can
// be, and filled in from the operations log where it cannot.
// BuildModelPending lists what the model found or wrote that nobody has
// accepted or rejected yet. It is not offered for sending (accepting is still
// the filter); it is the step before, so the page never looks empty while the
// model's work waits for a decision.
func BuildModelPending(open []book.Item) []QueueItem {
	out := []QueueItem{}
	for _, it := range open {
		kind := ModelKind(it.Finding)
		if kind == "" || it.Reaction != nil {
			continue
		}
		name := it.Name
		if name == "" {
			name = it.Title
		}
		out = append(out, QueueItem{FindingID: it.ID, CheckID: it.CheckID, Name: name, Repo: it.Location.Repo, File: it.Location.File,
			Line: it.Location.StartLine, Symbol: it.Location.Symbol, At: it.CreatedAt, Kind: kind, Route: finding.RouteOf(it.Finding).Key})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

func (s *server) modelPending(r *http.Request) []QueueItem {
	if s.cfg.Recs == nil {
		return []QueueItem{}
	}
	items, _ := s.cfg.Recs.List(r.Context(), book.Filter{View: "open"})
	return BuildModelPending(items)
}

func (s *server) modelQueue(r *http.Request) []QueueItem {
	if s.cfg.Recs == nil || s.cfg.Console == nil {
		return []QueueItem{}
	}
	done := s.cfg.Console.Contributions()
	items, _ := s.cfg.Recs.List(r.Context(), book.Filter{View: "accepted"})
	out := BuildModelQueue(items, done)
	byID := map[string]book.Item{}
	have := map[string]bool{}
	for _, it := range items {
		byID[it.ID] = it
	}
	for _, q := range out {
		have[q.FindingID] = true
	}
	sent := map[string]bool{}
	for _, c := range done {
		if id, ok := strings.CutPrefix(c.Source, "finding:"); ok {
			sent[id] = true
		}
	}
	es, _ := s.cfg.Console.Events(events.Filter{Kinds: []string{events.KindReaction}, Limit: 2000})
	for _, e := range es {
		if e.Label != string(graph.ReactionAccepted) {
			continue
		}
		kind, route := "", str(e.Data, "route")
		switch route {
		case finding.RouteModelFound:
			kind = "candidate-rule"
		case finding.RouteModelFix:
			kind = "fix-template"
		default:
			continue
		}
		id := str(e.Data, "finding_id")
		if id == "" || have[id] || sent[id] {
			continue
		}
		// Only what is still an open question: a finding that has since
		// been rejected or has gone away is not worth offering.
		it, ok := byID[id]
		if !ok {
			continue
		}
		have[id] = true
		name := it.Name
		if name == "" {
			name = str(e.Data, "title")
		}
		out = append(out, QueueItem{FindingID: id, CheckID: e.CheckID, Name: name, Repo: e.Repo,
			File: it.Location.File, Line: it.Location.StartLine, Symbol: it.Location.Symbol,
			Reason: "accepted", By: e.Actor, At: e.At, Kind: kind, Route: route})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// str reads a string from an event's data.
func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func (s *server) apiQueue(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": s.queue(r), "from_model": s.modelQueue(r)})
}

// apiDraft returns what a contribution would contain, for the CLI to show
// and edit before sending (the same draft the review page shows).
func (s *server) apiDraft(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	d, err := s.cfg.Console.PrepareContribution(r.URL.Query().Get("from"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draft": d})
}
