// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Which branch scans a signed-in person may see: those of repositories they
// can open on their code host, and those of public GitHub repositories, which
// are not in anyone's repository list. Pre-Merge's rows, View, Report and the
// Findings page all ask here, so a row that is listed always opens.
//
// A repository can be made private after it was scanned, so being public is
// asked again now and then rather than trusted for as long as the scan is kept.

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghscan"
)

const (
	// publicMaxAge is how long an answer from GitHub is used. Without a
	// sign-in GitHub allows about 60 requests an hour.
	publicMaxAge = time.Hour
	// publicRetry is how soon to ask again when GitHub could not answer.
	publicRetry = 5 * time.Minute
	// publicTimeout bounds how long a page waits for GitHub.
	publicTimeout = 5 * time.Second
)

// publicRepos remembers which scanned repositories are public.
type publicRepos struct {
	mu sync.Mutex
	m  map[string]publicAnswer
}

type publicAnswer struct {
	public bool
	next   time.Time // when to ask again
}

// stillPublic asks GitHub, without a sign-in, whether a repository that was
// public when scanned still is. When GitHub cannot be reached or is limiting
// requests, the last answer stands; before the first one, that is the scan's.
func (s *server) stillPublic(ctx context.Context, repo string) bool {
	k, now := strings.ToLower(repo), time.Now()
	s.public.mu.Lock()
	last, known := s.public.m[k]
	s.public.mu.Unlock()
	if known && now.Before(last.next) {
		return last.public
	}
	ctx, cancel := context.WithTimeout(ctx, publicTimeout)
	defer cancel()
	info, err := ghscan.RepoInfo(ctx, s.publicHosts(), "", repo)
	ans := publicAnswer{public: !info.Private, next: now.Add(publicMaxAge)}
	switch {
	case err == nil:
	case ghapp.IsStatus(err, http.StatusNotFound) || ghapp.IsStatus(err, http.StatusUnauthorized):
		ans.public = false
	default:
		ans = publicAnswer{public: !known || last.public, next: now.Add(publicRetry)}
	}
	s.public.mu.Lock()
	defer s.public.mu.Unlock()
	if s.public.m == nil {
		s.public.m = map[string]publicAnswer{}
	}
	s.public.m[k] = ans
	return ans.public
}

// publicScanned says whether the branch findings kept under a repository's
// name are those of a public GitHub repository. Findings do not say which host
// they came from, so a scan of the same name on another host rules it out.
func (s *server) publicScanned(ctx context.Context, repo string) bool {
	if s.cfg.Branches == nil {
		return false
	}
	found := false
	for _, x := range s.cfg.Branches.Scans() { // newest first
		if !strings.EqualFold(x.Repo, repo) {
			continue
		}
		if x.Host != "" || (!found && x.Visibility != "public") {
			return false
		}
		found = true
	}
	return found && s.stillPublic(ctx, repo)
}

// canReadScan says whether the request's person may see a scan.
func (s *server) canReadScan(ctx context.Context, sc *ghscan.Scan) bool {
	rd := readerOf(ctx)
	if rd == nil || (sc.Host == rd.se.host && s.canRead(rd.se, sc.Repo)) {
		return true
	}
	return sc.Host == "" && sc.Visibility == "public" && s.stillPublic(ctx, sc.Repo)
}

// visibleScanRows are the scans this request's person may see. Rows are made
// before any is hidden, so "earlier scan" means the same for everyone.
func (s *server) visibleScanRows(ctx context.Context) []scanRow {
	rows := scanRows(s.cfg.Branches.Scans())
	if readerOf(ctx) == nil {
		return rows
	}
	out := rows[:0]
	for _, x := range rows {
		if s.canReadScan(ctx, &x.Scan) {
			out = append(out, x)
		}
	}
	return out
}

// visibleRunning are the scans going on now that this person may see. A
// public one was checked with GitHub when it started.
func (s *server) visibleRunning(ctx context.Context) []ghscan.Running {
	all := s.cfg.Branches.Running()
	rd := readerOf(ctx)
	if rd == nil {
		return all
	}
	out := make([]ghscan.Running, 0, len(all))
	for _, x := range all {
		if x.Visibility == "public" || s.canRead(rd.se, x.Repo) {
			out = append(out, x)
		}
	}
	return out
}

// reachRepo re-reads a signed-in person's repositories when the one asked for
// is not among them: it may have been added on the code host just now.
func (s *server) reachRepo(r *http.Request, repo string) {
	if rd := readerOf(r.Context()); rd != nil && !s.canRead(rd.se, repo) {
		_ = s.refreshRepos(r.Context(), r, rd.se, reposMaxAge)
	}
}

// outOfReach names the person when their sign-in does not reach repo, so an
// empty Findings page can say why. It says the same whether or not anything
// is kept for that repository.
func (s *server) outOfReach(ctx context.Context, repo string) string {
	rd := readerOf(ctx)
	if rd == nil || repo == "" || s.canRead(rd.se, repo) || s.publicScanned(ctx, repo) {
		return ""
	}
	return rd.se.user.Login + " on " + hostTitle(rd.se.host)
}
