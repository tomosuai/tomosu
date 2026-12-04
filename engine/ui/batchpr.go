// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// One pull request for a repository's accepted fixes.
//
// Accepting forty findings one at a time opens forty pull requests. This
// puts every accepted fix of one repository that is not already in a pull
// request onto one branch and opens a single one, which is what a reviewer
// wants to read.

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/fixpr"
)

// pendingPRs is the accepted findings of each repository that carry a
// drop-in fix and are not in a pull request yet, newest first.
func (s *server) pendingPRs(r *http.Request) map[string][]*book.Item {
	return s.pendingPRsIn(r.Context())
}

// pendingPRsIn is pendingPRs without a request, for background tasks.
func (s *server) pendingPRsIn(ctx context.Context) map[string][]*book.Item {
	out := map[string][]*book.Item{}
	if s.cfg.Recs == nil || s.cfg.FixPRs == nil {
		return out
	}
	items, err := s.cfg.Recs.List(ctx, book.Filter{View: "accepted"})
	if err != nil {
		return out
	}
	for i := range items {
		it := items[i]
		if it.Location.Repo == "" || !it.Fix.HasChange() {
			continue
		}
		if rec := s.cfg.FixPRs.ForFinding(it.ID); rec != nil {
			continue
		}
		out[it.Location.Repo] = append(out[it.Location.Repo], &it)
	}
	return out
}

// pendingRow is one repository's accepted fixes: those waiting for a pull
// request, those already in one, and those with nothing to put in one.
type pendingRow struct {
	Repo string
	// N is how many accepted fixes could go in a pull request now.
	N int
	// Open is the pull requests already carrying this repository's fixes.
	Open []prLink
	// NoFix counts accepted findings with no drop-in change — guidance, or
	// a runtime signal. They are not waiting for anything, and saying so
	// beats leaving a repository off the list for no visible reason.
	NoFix int
}

// prLink is one open pull request.
type prLink struct {
	Number int
	URL    string
	N      int
	State  string
	Base   string
}

// Anything reports whether this repository is worth a row.
func (p pendingRow) Anything() bool { return p.N > 0 || len(p.Open) > 0 || p.NoFix > 0 }

// repoState gathers, per repository, what its accepted findings amount to.
// The Findings page shows one row per repository, or just the chosen one.
func (s *server) repoState(r *http.Request, only string) []pendingRow {
	rows := map[string]*pendingRow{}
	get := func(repo string) *pendingRow {
		if rows[repo] == nil {
			rows[repo] = &pendingRow{Repo: repo}
		}
		return rows[repo]
	}
	if s.cfg.Recs == nil {
		return nil
	}
	items, err := s.cfg.Recs.List(r.Context(), book.Filter{View: "accepted"})
	if err != nil {
		return nil
	}
	seen := map[string]*prLink{}
	for i := range items {
		it := items[i]
		repo := it.Location.Repo
		if repo == "" || (only != "" && repo != only) {
			continue
		}
		row := get(repo)
		var rec *fixpr.Record
		if s.cfg.FixPRs != nil {
			rec = s.cfg.FixPRs.ForFinding(it.ID)
		}
		switch {
		case rec != nil:
			l := seen[rec.URL]
			if l == nil {
				l = &prLink{Number: rec.Number, URL: rec.URL, State: rec.State, Base: rec.Base}
				seen[rec.URL] = l
				row.Open = append(row.Open, prLink{})
				row.Open[len(row.Open)-1] = *l
			}
			l.N++
			for j := range row.Open {
				if row.Open[j].URL == l.URL {
					row.Open[j].N = l.N
				}
			}
		case !it.Fix.HasChange():
			row.NoFix++
		default:
			row.N++
		}
	}
	var out []pendingRow
	for _, row := range rows {
		if row.Anything() {
			out = append(out, *row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Repo < out[j].Repo
	})
	return out
}

// batchPR opens one pull request for a repository's accepted fixes.
func (s *server) batchPR(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.FormValue("repo"))
	back := "/findings"
	if repo != "" {
		back = "/findings?repo=" + url.QueryEscape(repo)
	}
	if s.cfg.FixPRs == nil || s.app() == nil {
		redirectOr(w, r, back, http.StatusNotFound, "connect GitHub to open fix pull requests", nil)
		return
	}
	se := s.githubSession(r)
	if se == nil {
		redirectOr(w, r, back, http.StatusUnauthorized, "sign in with GitHub: the pull request is opened as you", nil)
		return
	}
	if _, msg, ok := s.allow(r, scopeWrite, repo); !ok {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	items := s.pendingPRs(r)[repo]
	if len(items) == 0 {
		redirectOr(w, r, back, http.StatusBadRequest, "nothing accepted in "+repo+" is waiting for a pull request", nil)
		return
	}
	tok, user, err := s.GitHubToken(r.Context(), r)
	if err != nil {
		redirectOr(w, r, back, http.StatusUnauthorized, err.Error(), nil)
		return
	}
	res, err := s.cfg.FixPRs.OpenBatch(r.Context(), items, tok, user.Login, func(id string) string { return baseURL(r) + "/findings/" + url.PathEscape(id) })
	if gb := gateOf(err); gb != nil {
		s.event("ci/cd check", user.Login, "held back the pull request for "+repo+": "+gb.Error())
		if wantsHTML(r) {
			sep := "?"
			if strings.Contains(back, "?") {
				sep = "&"
			}
			http.Redirect(w, r, back+sep+url.Values{"gate": {s.gates.put(gb)}}.Encode(), http.StatusSeeOther)
			return
		}
		writeJSON(w, http.StatusConflict, map[string]any{"error": gb.Error(), "gate": gb})
		return
	}
	if err != nil {
		redirectOr(w, r, back, http.StatusBadGateway, "The pull request did not open: "+err.Error(), nil)
		return
	}
	s.event("fix pull request", user.Login, "opened one pull request for "+strconv.Itoa(len(res.Records))+" accepted fixes in "+repo)
	if wantsHTML(r) {
		q := url.Values{"repo": {repo}, "done": {"batch"}, "n": {strconv.Itoa(len(res.Records))},
			"pr": {res.PR.URL}, "skipped": {strconv.Itoa(len(res.Skipped))}}
		http.Redirect(w, r, "/findings?"+q.Encode(), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pull_request": res.PR, "findings": len(res.Records), "skipped": res.Skipped})
}
