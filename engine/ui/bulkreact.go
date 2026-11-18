package ui

// Accept all and Reject all on the Findings page, beside Auto Fix.
//
// For the chosen repository they record one decision for every open finding
// nobody has decided yet: Accepted, or Rejected with no reason. They only
// record the decision. Unlike a single Accept they never open a pull
// request (the Findings page still offers "Open one pull request" for the
// accepted fixes afterwards), and unlike Auto Fix they make no plan.

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/graph"
)

func (s *server) bulkReactRoutes(mux *http.ServeMux) {
	if s.cfg.Recs == nil {
		return
	}
	mux.HandleFunc("POST /findings/accept-all", s.bulkReact(graph.ReactionAccepted))
	mux.HandleFunc("POST /findings/reject-all", s.bulkReact(graph.ReactionRejected))
	mux.HandleFunc("POST /api/findings/accept-all", s.bulkReact(graph.ReactionAccepted))
	mux.HandleFunc("POST /api/findings/reject-all", s.bulkReact(graph.ReactionRejected))
}

// bulkReact records reaction for every open, undecided finding of one repository.
func (s *server) bulkReact(reaction string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		repo := strings.TrimSpace(r.FormValue("repo"))
		back := "/findings"
		if repo != "" {
			back = "/findings?repo=" + url.QueryEscape(repo)
		}
		if repo == "" {
			redirectOr(w, r, back, http.StatusBadRequest, "choose a repository first: this works on one repository at a time", nil)
			return
		}
		all, err := s.cfg.Recs.List(r.Context(), book.Filter{View: "open"})
		if err != nil {
			redirectOr(w, r, back, http.StatusInternalServerError, err.Error(), nil)
			return
		}
		var ids []string
		for _, it := range all {
			if it.Location.Repo == repo && s.bulkCanDecide(reaction, it.Reaction, it.ID) {
				ids = append(ids, it.ID)
			}
		}
		actor, msg, ok := s.allow(r, scopeWrite, repo)
		if !ok {
			redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
			return
		}
		source := "api"
		if wantsHTML(r) {
			source = "ui"
		}
		if actor != "machine key" {
			source += ":" + actor
		}
		note := "Accepted all open findings in " + repo
		verb := "bulk accept"
		if reaction == graph.ReactionRejected {
			note, verb = "Rejected all open findings in "+repo, "bulk reject"
		}
		var done, skipped int
		var problems []string
		for _, id := range ids {
			cur, err := s.cfg.Recs.Get(r.Context(), id)
			if err != nil || cur == nil || !s.bulkCanDecide(reaction, cur.Reaction, id) {
				skipped++ // decided meanwhile, or gone
				continue
			}
			if _, err := s.cfg.Recs.React(r.Context(), id, reaction, "", note, source); err != nil {
				problems = append(problems, id+": "+err.Error())
				continue
			}
			done++
		}
		s.event(verb, actor, fmt.Sprintf("%s: %d finding(s) in %s, %d already decided", reaction, done, repo, skipped))
		if !wantsHTML(r) {
			key := "accepted"
			if reaction == graph.ReactionRejected {
				key = "rejected"
			}
			writeJSON(w, http.StatusOK, map[string]any{key: done, "skipped": skipped, "problems": problems})
			return
		}
		q := url.Values{"repo": {repo}, "done": {"bulk-" + reaction}, "n": {strconv.Itoa(done)}}
		if skipped > 0 {
			q.Set("skipped", strconv.Itoa(skipped))
		}
		if len(problems) > 0 {
			q.Set("problem", "Some decisions were not recorded: "+strings.Join(problems, "; "))
		}
		http.Redirect(w, r, "/findings?"+q.Encode(), http.StatusSeeOther)
	}
}

// bulkCanDecide: a finding nobody decided yet can be accepted or rejected.
// Reject all also takes back an Accept that has no pull request yet (accepted
// findings stay on the open list, so otherwise Reject all would skip them
// after an Accept all). One already in a pull request is left alone.
func (s *server) bulkCanDecide(reaction string, cur *graph.Reaction, id string) bool {
	if cur == nil {
		return true
	}
	if reaction == graph.ReactionRejected && cur.Reaction == graph.ReactionAccepted {
		return s.cfg.FixPRs == nil || s.cfg.FixPRs.ForFinding(id) == nil
	}
	return false
}

const bulkReactHTML = `{{define "bulkbtns"}}{{if .Repo}}{{if .NoAccept}}<span class="inline bulk"><button type="button" class="bulkbtn accept" disabled title="You just rejected everything here">Accept all</button></span>{{else}}<form method="post" action="/findings/accept-all" class="inline bulk" onsubmit="return confirm('Accept every open finding in {{.Repo}}? This only records the decision; no pull request is opened.')"><input type="hidden" name="format" value="html"><input name="repo" value="{{.Repo}}" type="hidden"><button type="submit" class="bulkbtn accept" title="Accept every open finding in {{.Repo}}; no pull request is opened" data-busy="Accepting…">Accept all</button></form>{{end}}
{{if .NoReject}}<span class="inline bulk"><button type="button" class="bulkbtn reject" disabled title="You just accepted everything here">Reject all</button></span>{{else}}<form method="post" action="/findings/reject-all" class="inline bulk" onsubmit="return confirm('Reject every open finding in {{.Repo}}? Rejected findings are hidden from the open list; accepted ones without a pull request are rejected too.')"><input type="hidden" name="format" value="html"><input name="repo" value="{{.Repo}}" type="hidden"><button type="submit" class="bulkbtn reject" title="Reject every open finding in {{.Repo}}" data-busy="Rejecting…">Reject all</button></form>{{end}}{{else}}<span class="inline bulk"><button type="button" class="bulkbtn accept" disabled title="Choose a repository first: this works on one repository at a time">Accept all</button> <button type="button" class="bulkbtn reject" disabled title="Choose a repository first: this works on one repository at a time">Reject all</button></span>{{end}}{{end}}
{{define "bulkdone"}}{{if eq .Done "bulk-accepted"}}<div class="banner good"><strong>Accepted</strong></div>{{end}}{{if eq .Done "bulk-rejected"}}<div class="banner good"><strong>Rejected</strong></div>{{end}}{{end}}`
