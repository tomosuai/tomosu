// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Who may look at the console (security review S1).
//
// Findings carry source excerpts, drop-in patches and the model's reasoning,
// so reading them needs the same proof as changing them, except on the
// engine's own computer. run.console_read decides:
//
//   - auto (the default): a browser on the engine's own computer (or a
//     console published only to it, --local-console) reads freely, as
//     before; anyone else signs in, unlocks the browser, or sends a key.
//   - sign-in: everyone signs in, unlocks or sends a key.
//   - open: anyone who can reach the console reads, as older versions did.
//
// Signing in, the one-time unlock link, static files and the health answers
// stay open, so people can always reach the sign-in page and probes keep
// working. Changes are unaffected: they always go through allow.
//
// Someone signed in with GitHub, GitLab or Bitbucket sees only the findings
// of repositories they can open there (and local code); findings of other
// repositories are hidden as if they did not exist. What a branch scan found
// in a public repository is the exception: anyone can read that code, so
// anyone who may read the console sees it (publicscan.go).

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/config"
)

// readOpenPaths answer without sign-in: what signing in needs, and health.
var readOpenPaths = []string{
	"/unlock", "/auth/", "/connect/", "/cli/login", "/static/", "/favicon.svg",
	"/api/auth/me", "/api/health", "/api/runtime/status",
}

func readOpen(path string) bool {
	for _, p := range readOpenPaths {
		if path == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(path, p)) || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// readMode is run.console_read, defaulting to auto.
func (s *server) readMode() string {
	if s.cfg.ReadAccess != nil {
		switch m := strings.ToLower(strings.TrimSpace(s.cfg.ReadAccess())); m {
		case config.ConsoleReadSignIn, config.ConsoleReadOpen:
			return m
		}
	}
	return config.ConsoleReadAuto
}

// mayRead says whether this request may look at the console's data.
func (s *server) mayRead(r *http.Request) bool {
	switch s.readMode() {
	case config.ConsoleReadOpen:
		return true
	case config.ConsoleReadAuto:
		if s.fromThisComputer(r) {
			return true
		}
	}
	return s.headerKey(r) || s.queryKey(r) || s.session(r) != nil
}

// headerKey checks a key in the Authorization header only. The gate never
// reads a request body: handlers bound the body first (review C5).
func (s *server) headerKey(r *http.Request) bool {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	_, ok := s.keyName(tok)
	return tok != "" && ok
}

// queryKey checks ?token= on a read, as machineKey does for GETs.
func (s *server) queryKey(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	tok := r.URL.Query().Get("token")
	_, ok := s.keyName(tok)
	return tok != "" && ok
}

type readFilterKey struct{}

// reader is the signed-in person a request's findings and scans are
// filtered for.
type reader struct {
	s  *server
	se *session
}

// readerOf returns the person to filter for, or nil when this request sees
// everything (the engine's own computer, a key).
func readerOf(ctx context.Context) *reader {
	rd, _ := ctx.Value(readFilterKey{}).(*reader)
	return rd
}

// readGate refuses reads this request may not make, and marks the request
// with the repositories its signed-in person may see.
func (s *server) readGate(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.ServeHTTP(w, s.withReadFilter(r))
			return
		}
		if readOpen(r.URL.Path) || s.mayRead(r) {
			h.ServeHTTP(w, s.withReadFilter(r))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			msg := "sign in first: open the console in a browser and sign in, or send a key (Authorization: Bearer)"
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
			return
		}
		next := r.URL.Path
		if r.URL.RawQuery != "" {
			next += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, "/unlock?next="+url.QueryEscape(next), http.StatusSeeOther)
	})
}

// withReadFilter attaches, for a person signed in with a code host, the
// check that hides findings of repositories they cannot open.
func (s *server) withReadFilter(r *http.Request) *http.Request {
	if s.headerKey(r) || s.queryKey(r) {
		return r
	}
	se := s.session(r)
	if se == nil || se.key {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), readFilterKey{}, &reader{s: s, se: se}))
}

// canRead says whether a signed-in person may see findings of repo: any
// repository in their list (read access is enough), local code, and
// findings that belong to no repository.
func (s *server) canRead(se *session, repo string) bool {
	if se.key || strings.TrimSpace(repo) == "" {
		return true
	}
	key, local := s.repoKey(se, repo)
	if key != "" {
		_, ok := se.repoMap()[key]
		return ok
	}
	return local
}

// readable says whether the request's person may see a finding.
func readable(ctx context.Context, it *book.Item) bool {
	rd := readerOf(ctx)
	if rd == nil || rd.s.canRead(rd.se, it.Location.Repo) {
		return true
	}
	// Only a branch scan's findings carry a branch. Findings from a code
	// index can hold production evidence, which is never public.
	return it.Location.Branch != "" && rd.s.publicScanned(ctx, it.Location.Repo)
}

// errHidden is a finding the person may not see; it reads as "not found".
var errHidden = errors.New("finding not found")

// visibleRecs hides findings of repositories the request's person cannot
// open, for every page and answer that lists or reads findings.
type visibleRecs struct{ Recs }

func (v visibleRecs) List(ctx context.Context, f book.Filter) ([]book.Item, error) {
	items, err := v.Recs.List(ctx, f)
	if readerOf(ctx) == nil {
		return items, err
	}
	out := items[:0:0]
	type place struct {
		repo   string
		branch bool
	}
	seen := map[place]bool{} // one answer for all of a repository's findings
	for i := range items {
		k := place{items[i].Location.Repo, items[i].Location.Branch != ""}
		ok, known := seen[k]
		if !known {
			ok = readable(ctx, &items[i])
			seen[k] = ok
		}
		if ok {
			out = append(out, items[i])
		}
	}
	return out, err
}

func (v visibleRecs) Get(ctx context.Context, id string) (*book.Item, error) {
	it, err := v.Recs.Get(ctx, id)
	if it != nil && !readable(ctx, it) {
		return nil, nil
	}
	return it, err
}

func (v visibleRecs) React(ctx context.Context, id, reaction, reason, note, source string) (*book.Item, error) {
	if it, err := v.Recs.Get(ctx, id); err == nil && it != nil && !readable(ctx, it) {
		return nil, errHidden
	}
	return v.Recs.React(ctx, id, reaction, reason, note, source)
}
