package ui

// One pull request for a repository's accepted fixes.
//
// Accepting forty findings one at a time opens forty pull requests. This
// puts every accepted fix of one repository that is not already in a pull
// request onto one branch and opens a single one, which is what a reviewer
// wants to read.

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
)

// pendingPRs is the accepted findings of each repository that carry a
// drop-in fix and are not in a pull request yet, newest first.
func (s *server) pendingPRs(r *http.Request) map[string][]*book.Item {
	out := map[string][]*book.Item{}
	if s.cfg.Recs == nil || s.cfg.FixPRs == nil {
		return out
	}
	items, err := s.cfg.Recs.List(r.Context(), book.Filter{View: "accepted"})
	if err != nil {
		return out
	}
	for i := range items {
		it := items[i]
		if it.Location.Repo == "" || !it.Fix.DropIn() || it.Origin == finding.OriginRuntime {
			continue
		}
		if rec := s.cfg.FixPRs.ForFinding(it.ID); rec != nil {
			continue
		}
		out[it.Location.Repo] = append(out[it.Location.Repo], &it)
	}
	return out
}

// pendingRow is one repository with fixes waiting for a pull request.
type pendingRow struct {
	Repo string
	N    int
}

// pendingRows is pendingPRs as a list, biggest first, for a page to offer.
func pendingRows(m map[string][]*book.Item) []pendingRow {
	var out []pendingRow
	for repo, items := range m {
		out = append(out, pendingRow{Repo: repo, N: len(items)})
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
