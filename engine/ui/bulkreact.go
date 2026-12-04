// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Accept all and Reject all on the Findings page, beside Auto Fix.
//
// For the chosen repository they record one decision for every open finding
// nobody has decided yet: Accepted, or Rejected with no reason. Accept all
// then opens one pull request for the repository with every accepted fix
// that has a code change, as the person (the same path as Auto Fix's Apply
// plan); without a code-host sign-in it records the
// decisions and says how to open it. Reject all only records.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/autofix"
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
		if reaction == graph.ReactionAccepted {
			// Accept all is the person's explicit Accept for every finding,
			// so their fixes go into one pull request for the repository,
			// as Auto Fix's Apply plan does (opened as them).
			s.acceptAll(w, r, repo, ids, actor, source, note, verb)
			return
		}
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

// acceptAll accepts ids through the Auto Fix apply path: the decisions
// are recorded, then one pull request per repository is opened as the
// person for every accepted fix with a code change.
func (s *server) acceptAll(w http.ResponseWriter, r *http.Request, repo string, ids []string, actor, source, note, verb string) {
	pl := &autofixPlan{ID: "accept-all-" + strconv.FormatInt(time.Now().UnixNano(), 36), Repo: repo, Repos: []string{repo},
		Back: "/findings?repo=" + url.QueryEscape(repo), Actor: actor, At: time.Now()}
	ar := applyRequest{Plan: pl, Keep: map[string]bool{}, Actor: actor, Base: baseURL(r), Source: source,
		Note: note, Event: verb, Done: "bulk-" + graph.ReactionAccepted}
	for _, id := range ids {
		pl.Rows = append(pl.Rows, planRow{Decision: autofix.Decision{FindingID: id, Action: autofix.Accept, By: "person"}})
		ar.Keep[id] = true
	}
	s.prSession(r, &ar)
	if inBackground(r) {
		t, _ := s.tasks.start("apply", pl.ID, "Accept all · "+repo, actor)
		go s.applyTask(t.ID, ar)
		writeJSON(w, http.StatusAccepted, map[string]any{"task": t})
		return
	}
	res := s.applyPlan(context.WithoutCancel(r.Context()), ar, nil)
	if !wantsHTML(r) {
		writeJSON(w, http.StatusOK, map[string]any{"accepted": res.Accepted, "skipped": res.Skipped, "problems": res.Problems, "pull_request": res.PR, "note": res.PRNote, "gate": res.Gate})
		return
	}
	http.Redirect(w, r, res.Dest, http.StatusSeeOther)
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

const bulkReactHTML = `{{define "bulkbtns"}}{{if .Repo}}{{if .NoAccept}}<span class="inline bulk"><button type="button" class="bulkbtn accept" disabled title="You just rejected everything here">Accept all</button></span>{{else}}<form method="post" action="/findings/accept-all" class="inline bulk" data-task-form data-confirm="Accept every open finding in {{.Repo}}? Their fixes go into one pull request, opened as you."><input type="hidden" name="format" value="html"><input name="repo" value="{{.Repo}}" type="hidden"><button type="submit" class="bulkbtn accept" title="Accept every open finding in {{.Repo}} and open one pull request with their fixes" data-busy="Accepting…">Accept all</button></form>{{end}}
{{if .NoReject}}<span class="inline bulk"><button type="button" class="bulkbtn reject" disabled title="You just accepted everything here">Reject all</button></span>{{else}}<form method="post" action="/findings/reject-all" class="inline bulk" data-confirm="Reject every open finding in {{.Repo}}? Rejected findings are hidden from the open list; accepted ones without a pull request are rejected too."><input type="hidden" name="format" value="html"><input name="repo" value="{{.Repo}}" type="hidden"><button type="submit" class="bulkbtn reject" title="Reject every open finding in {{.Repo}}" data-busy="Rejecting…">Reject all</button></form>{{end}}{{else}}<span class="inline bulk"><button type="button" class="bulkbtn accept" disabled title="Choose a repository first: this works on one repository at a time">Accept all</button> <button type="button" class="bulkbtn reject" disabled title="Choose a repository first: this works on one repository at a time">Reject all</button></span>{{end}}{{end}}
{{define "bulkdone"}}{{if eq .Done "bulk-accepted"}}<div class="banner good"><strong>Accepted</strong>{{with .PR}} · <a href="{{.}}">Pull request opened →</a>{{end}}{{with .PRNote}} {{.}}{{end}}</div>{{end}}{{if eq .Done "bulk-rejected"}}<div class="banner good"><strong>Rejected</strong></div>{{end}}{{end}}`
