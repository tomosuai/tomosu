// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Fix pull requests: Accept on a finding opens one as the
// signed-in person; the dashboard counts them; their status is refreshed
// from GitHub.

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/fixpr"
)

// FixPRs opens and tracks fix pull requests.
type FixPRs interface {
	// Open opens (or finds) the fix pull request for an accepted finding,
	// with the accepting person's GitHub token.
	Open(ctx context.Context, it *book.Item, token, login, link string) (*fixpr.Record, error)
	// OpenBatch opens one pull request for several accepted findings of
	// one repository, rather than one each.
	OpenBatch(ctx context.Context, items []*book.Item, token, login string, link func(id string) string) (*fixpr.BatchResult, error)
	// Record keeps a pull request opened elsewhere (the CLI).
	Record(rec fixpr.Record) error
	List() ([]fixpr.Record, error)
	ForFinding(id string) *fixpr.Record
	// Refresh asks GitHub about open pull requests.
	Refresh(ctx context.Context) error
	// OpenOn opens (or adds to) the fix merge request or pull request on
	// GitLab or Bitbucket, as the accepting person.
	OpenOn(ctx context.Context, it *book.Item, f fixpr.Forge, login, link string) (*fixpr.Record, error)
	// RefreshOn checks a host's open requests as the person signed in there.
	RefreshOn(ctx context.Context, f fixpr.Forge, canRead func(repo string) bool) error
}

func (s *server) fixPRRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/fix-prs", s.apiFixPRs)
	mux.HandleFunc("POST /api/fix-prs/refresh", s.refreshFixPRs)
}

func (s *server) apiFixPRs(w http.ResponseWriter, r *http.Request) {
	if s.cfg.FixPRs == nil {
		writeJSON(w, http.StatusOK, map[string]any{"pull_requests": []any{}, "stats": fixpr.Summarise(nil, time.Time{})})
		return
	}
	rs, err := s.cfg.FixPRs.List()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if rs == nil {
		rs = []fixpr.Record{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pull_requests": rs, "stats": fixpr.Summarise(rs, time.Time{})})
}

func (s *server) refreshFixPRs(w http.ResponseWriter, r *http.Request) {
	html := wantsHTML(r)
	if _, msg, ok := s.allow(r, scopeWrite, ""); !ok {
		if html {
			redirectOr(w, r, "/dashboard", http.StatusUnauthorized, msg, nil)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
		return
	}
	if s.cfg.FixPRs == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "fix pull requests need the running engine"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	err := s.cfg.FixPRs.Refresh(ctx)
	if html {
		if err != nil {
			redirectOr(w, r, "/dashboard", http.StatusBadGateway, err.Error(), nil)
			return
		}
		redirectOr(w, r, "/dashboard", http.StatusOK, "pull request status refreshed", nil)
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.apiFixPRs(w, r)
}

// reportedPR is a pull request the CLI opened and reports with its Accept.
func reportedPR(r *http.Request, it *book.Item, actor string) *fixpr.Record {
	u := r.FormValue("pr_url")
	if u == "" {
		return nil
	}
	n, err := strconv.Atoi(r.FormValue("pr_number"))
	if err != nil || n <= 0 {
		return nil
	}
	return &fixpr.Record{FindingID: it.ID, CheckID: it.CheckID, Category: it.Category, Repo: r.FormValue("pr_repo"), Number: n, URL: u,
		Branch: r.FormValue("pr_branch"), State: fixpr.StateOpen, AutoMerge: r.FormValue("pr_auto_merge") == "1",
		OpenedBy: firstOr(r.FormValue("pr_by"), actor), FixSource: firstOr(r.FormValue("pr_fix_source"), "template"), OpenedAt: time.Now().UTC()}
}

// fixSource names where a finding's fix came from, for the statistics.
func fixSource(it *book.Item) string {
	if it.Fix != nil && strings.HasPrefix(it.Fix.Kind, "ai") {
		return "ai-drafted"
	}
	return "template"
}
