package ui

// The "Ready to contribute" queue (CLAUDE.md §6.4e): rejected findings whose
// reason says the rule or its fix was wrong, not yet turned into a
// contribution. Nothing is sent from here; each row opens the review page.

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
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
			Line: it.Location.StartLine, Symbol: it.Location.Symbol, Reason: r.Reason, Note: r.Note, By: by, At: r.At, Kind: ContributionKind(r.Reason)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

func (s *server) queue(r *http.Request) []QueueItem {
	if s.cfg.Recs == nil || s.cfg.Console == nil {
		return []QueueItem{}
	}
	items, _ := s.cfg.Recs.List(r.Context(), book.Filter{View: "rejected"})
	return BuildQueue(items, s.cfg.Console.Contributions())
}

func (s *server) apiQueue(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": s.queue(r)})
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
