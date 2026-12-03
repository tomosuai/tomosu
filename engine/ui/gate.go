// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The Pro CI/CD check before a fix pull request opens: how the console shows
// that a pull request was held back, and what to do about it. The check
// itself is in the engine (cmd/engine/cigate.go); the page only shows its
// answer.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/graph"
)

// correctedFixes is what the book offers for the CI/CD check's corrected fixes
// (the real book has it; a test double need not).
type correctedFixes interface {
	UseCorrected(id string) bool
	UseOriginal(id string) bool
}

func (s *server) gateRoutes(mux *http.ServeMux) {
	if s.cfg.Recs == nil {
		return
	}
	mux.HandleFunc("POST /api/findings/gate/{id}/apply", s.gateApply)
	mux.HandleFunc("POST /api/findings/{id}/gate-fix", s.gateChoose)
}

// gateApply uses the corrected fixes of a blocked result and opens the pull
// request again. The findings are accepted (the person pressed the button),
// then the pull request is opened by the same path as the "open one pull
// request" button, which runs the CI/CD check again on the corrected changes:
// they open only if they pass. Opening it is GitHub's; on GitLab and Bitbucket
// the corrected fixes are chosen and the person accepts as usual.
func (s *server) gateApply(w http.ResponseWriter, r *http.Request) {
	gb := s.gates.get(r.PathValue("id"))
	back := "/findings"
	if gb == nil {
		redirectOr(w, r, back, http.StatusNotFound, "that CI/CD check result has expired; accept the findings again", nil)
		return
	}
	if gb.Repo != "" {
		back = "/findings?repo=" + url.QueryEscape(gb.Repo)
	}
	actor, msg, ok := s.allow(r, scopeWrite, gb.Repo)
	if !ok {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	ch, _ := s.cfg.Recs.(correctedFixes)
	used := 0
	if ch != nil {
		for _, f := range gb.Fixes {
			if ch.UseCorrected(f.ID) {
				used++
			}
		}
	}
	if used == 0 {
		redirectOr(w, r, back, http.StatusBadRequest, "there is no corrected fix to use", nil)
		return
	}
	s.event("ci/cd check", actor, fmt.Sprintf("chose the corrected fix for %d finding(s) in %s", used, gb.Repo))
	if s.cfg.FixPRs == nil || s.app() == nil || s.githubSession(r) == nil {
		redirectOr(w, r, back, http.StatusOK, "The corrected fixes are in use. Accept the findings to open the request.", nil)
		return
	}
	source := "api"
	if wantsHTML(r) {
		source = "ui"
	}
	if actor != "machine key" {
		source += ":" + actor
	}
	for _, id := range gb.IDs {
		if cur, err := s.cfg.Recs.Get(r.Context(), id); err == nil && cur != nil && cur.Reaction == nil {
			if _, err := s.cfg.Recs.React(r.Context(), id, graph.ReactionAccepted, "", "Accepted with the corrected fix after the CI/CD check", source); err != nil {
				redirectOr(w, r, back, http.StatusBadRequest, err.Error(), nil)
				return
			}
		}
	}
	_ = r.ParseForm()
	r.Form.Set("repo", gb.Repo)
	s.batchPR(w, r)
}

// gateChoose switches one finding between its original fix and the corrected
// one, from the finding's page. It opens nothing.
func (s *server) gateChoose(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	back := "/findings/" + url.PathEscape(id)
	it, err := s.cfg.Recs.Get(r.Context(), id)
	if err != nil || it == nil {
		redirectOr(w, r, "/findings", http.StatusNotFound, "no such finding", nil)
		return
	}
	actor, msg, ok := s.allow(r, scopeWrite, it.Location.Repo)
	if !ok {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	ch, _ := s.cfg.Recs.(correctedFixes)
	use := r.FormValue("use")
	done := false
	switch {
	case ch == nil:
	case use == "corrected":
		done = ch.UseCorrected(id)
	case use == "original":
		done = ch.UseOriginal(id)
	}
	if !done {
		redirectOr(w, r, back, http.StatusBadRequest, "there is no corrected fix to switch to", nil)
		return
	}
	s.event("ci/cd check", actor, "switched "+id+" to its "+use+" fix")
	redirectOr(w, r, back, http.StatusOK, "Now using the "+use+" fix.", nil)
}

// GateChecker is implemented by a FixPRs that has a CI/CD check. The pull
// requests of GitLab and Bitbucket open one finding at a time, so the set is
// checked once, up front.
type GateChecker interface {
	CheckGate(ctx context.Context, items []*book.Item) error
}

// gateTTL is how long a blocked result can be shown after it happened.
const gateTTL = time.Hour

// gateStore keeps blocked results in memory, so a redirect carries only an
// id and not a long list of recommendations in the address.
type gateStore struct {
	mu sync.Mutex
	m  map[string]gateEntry
}

type gateEntry struct {
	g  *fixpr.GateBlocked
	at time.Time
}

// put keeps a result and returns its id.
func (s *gateStore) put(g *fixpr.GateBlocked) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]gateEntry{}
	}
	for id, e := range s.m {
		if time.Since(e.at) > gateTTL {
			delete(s.m, id)
		}
	}
	id := newPlanID()
	g.ID = id
	s.m[id] = gateEntry{g: g, at: time.Now()}
	return id
}

// get returns a kept result, or nil when the id is unknown or old.
func (s *gateStore) get(id string) *fixpr.GateBlocked {
	if id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[id]
	if !ok || time.Since(e.at) > gateTTL {
		return nil
	}
	return e.g
}

// gateOf returns the CI/CD check's answer inside err, or nil.
func gateOf(err error) *fixpr.GateBlocked {
	var g *fixpr.GateBlocked
	if errors.As(err, &g) {
		return g
	}
	return nil
}

// gateText is the one-paragraph form for places with no room for the list: a
// failed Accept, a task's note.
func gateText(g *fixpr.GateBlocked) string {
	s := g.Headline() + "."
	if !g.Checked {
		return s + " " + g.Reason
	}
	if g.Summary != "" {
		s += " " + g.Summary
	}
	if l := g.Lines(); len(l) > 0 {
		s += " " + strings.Join(l, " ")
	}
	return s
}

// prFailText is why a pull request did not open: the CI/CD check's own words
// when it held it back, otherwise the prefix and the error.
func prFailText(prefix string, err error) string {
	if gb := gateOf(err); gb != nil {
		return gateText(gb)
	}
	return prefix + err.Error()
}

// gateHTML is the banner shown on the Findings and service pages when a pull
// request was held back. It takes the result, or nothing.
const gateHTML = `{{define "gateblocked"}}{{with .}}<div class="banner bad gateblock"><strong>{{.Headline}}</strong>
{{if .Checked}}{{with .Summary}}<p>{{.}}</p>{{end}}<p class="muted">The findings stay accepted. {{if .Fixes}}Use the corrected fixes below, or{{else}}Make the changes below, or{{end}} turn the CI/CD check off in Settings, then open the pull request again.</p>
{{if .Issues}}<ul class="gateissues">{{range .Issues}}<li><span class="tag">{{.Severity}}</span> <span class="code">{{.File}}{{if .Line}}:{{.Line}}{{end}}</span> {{.Problem}}{{with .Recommendation}}<br><em>Recommendation:</em> {{.}}{{end}} <a href="/findings/{{.ID}}#cicd">Open the finding</a></li>{{end}}</ul>{{end}}
{{if .Fixes}}<div class="gatefixes"><strong>Corrected fixes</strong>{{range .Fixes}}<details><summary><span class="code">{{.File}}</span> · {{if .Checked}}checked against the file{{else}}not checked against the file{{end}}</summary>{{with .Note}}<p class="muted">{{.}}</p>{{end}}{{template "diff" .Diff}}</details>{{end}}
<form method="post" action="/api/findings/gate/{{.ID}}/apply" class="inline"><input type="hidden" name="format" value="html"><button type="submit" data-busy="Checking and opening…">Use the corrected fixes, check again and open the pull request</button></form></div>{{end}}
{{else}}<p>{{.Reason}}</p><p class="muted">The findings stay accepted. Open the pull request again once this is sorted out, or turn the CI/CD check off in Settings.</p>{{end}}</div>{{end}}{{end}}`
