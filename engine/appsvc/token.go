// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/appcontract"
	"github.com/tomosuai/tomosu/engine/ghapp"
)

// StepPermissions are the permissions each workflow step gets, and nothing
// more: a scan reads code and reports (check run, pull request comment); a
// fix pushes a branch and opens a pull request.
var StepPermissions = map[string]map[string]string{
	appcontract.StepScan: {"contents": "read", "checks": "write", "pull_requests": "write", "metadata": "read"},
	appcontract.StepFix:  {"contents": "write", "pull_requests": "write", "metadata": "read"},
}

// stepEvents limit a step to the workflow events it is meant for: a fix
// pushes code, so only the fix workflow the service itself starts
// (workflow_dispatch) may ask for one. A step not listed here may run from
// any event that is not refused.
var stepEvents = map[string]map[string]bool{
	appcontract.StepFix: {"workflow_dispatch": true},
}

// refusedEvents are workflow events whose runs must never get a token:
// pull_request_target and workflow_run run with the base repository's rights
// on behalf of pull requests from forks.
var refusedEvents = map[string]bool{"pull_request_target": true, "workflow_run": true}

// pullEvents run for a pull request, at refs/pull/<n>/merge. GitHub gives
// such a run from a fork no OIDC token by default, but a private
// repository can send fork pull requests write tokens, and the OIDC token
// says nothing about forks: the service reads the pull request and refuses
// one whose head is in another repository.
var pullEvents = map[string]bool{"pull_request": true, "pull_request_review": true, "pull_request_review_comment": true}

// pullCheckPermissions are the token the service mints to read that pull
// request, and nothing more.
var pullCheckPermissions = map[string]string{"pull_requests": "read", "metadata": "read"}

var pullRef = regexp.MustCompile(`^refs/pull/([1-9][0-9]{0,9})/merge$`)

// pullNumber is the pull request number in a pull request run's ref, 0
// when the ref is not refs/pull/<n>/merge.
func pullNumber(ref string) int {
	m := pullRef.FindStringSubmatch(ref)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

const maxTokenBody = 4 << 10

// TokenReply is the answer to POST /token.
type TokenReply struct {
	Token       string            `json:"token"`
	ExpiresAt   time.Time         `json:"expires_at"`
	Repository  string            `json:"repository"`
	Permissions map[string]string `json:"permissions"`
}

// installationFromGitHub is the installation GitHub says covers repo, nil
// when there is none.
func (s *Server) installationFromGitHub(r *http.Request, repo string) (*Installation, error) {
	if repo == "" {
		return nil, nil
	}
	gi, err := s.gh.RepositoryInstallation(r.Context(), s.app, repo)
	if err != nil || gi == nil {
		return nil, err
	}
	return &Installation{ID: gi.ID, AccountID: gi.Account.ID, Login: gi.Account.Login, AccountType: gi.Account.Type, Suspended: gi.SuspendedAt != nil}, nil
}

// pullFromFork reads pull request n of the repository, with a token of
// the installation for that repository that can only read pull requests,
// and says whether it comes from a fork (or a deleted one).
func (s *Server) pullFromFork(r *http.Request, inst, repoID int64, repo string, n int) (bool, error) {
	tok, err := s.gh.ScopedInstallationToken(r.Context(), s.app, inst, ghapp.TokenScope{
		RepositoryIDs: []int64{repoID}, Permissions: maps.Clone(pullCheckPermissions)})
	if err != nil {
		return false, fmt.Errorf("token to read the pull request: %w", err)
	}
	return s.gh.PullFromFork(r.Context(), tok.Token, repo, n)
}

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if !s.limit.allow(clientIP(r, s.cfg.TrustProxy)) {
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusTooManyRequests, "too many token requests; try again shortly")
		return
	}
	scheme, raw, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	raw = strings.TrimSpace(raw)
	if !strings.EqualFold(scheme, "Bearer") || raw == "" {
		writeError(w, http.StatusUnauthorized, "send the workflow's OIDC token as Authorization: Bearer <token>")
		return
	}
	claims, err := s.verifier.Verify(r.Context(), raw)
	if err != nil {
		var ae *AuthError
		if errors.As(err, &ae) {
			s.logf("token: refused: %s", ae.msg)
			writeError(w, http.StatusUnauthorized, ae.msg)
			return
		}
		s.logf("token: %v", err)
		writeError(w, http.StatusServiceUnavailable, "the OIDC issuer's keys are unavailable; try again shortly")
		return
	}

	// From here the claims are GitHub's: what is refused, and what is
	// issued, is sent to the event sink (the repository, never who ran the
	// workflow).
	var req struct {
		Step string `json:"step"`
	}
	tokenEvent := func(name string, in *Installation, reason string) {
		e := newEvent(name).withRepo(claims.RepositoryID, claims.Repository).
			withDetail(eventDetail{Step: req.Step, EventName: claims.EventName, Reason: reason})
		if in != nil {
			e = e.withInstallation(*in)
		}
		s.emit(e)
	}
	refuse := func(in *Installation, reason string) { tokenEvent(appcontract.EventTokenRefused, in, reason) }
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxTokenBody))
	if err != nil {
		refuse(nil, appcontract.ReasonBadRequest)
		writeError(w, http.StatusBadRequest, "request body too large")
		return
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			req.Step = ""
			refuse(nil, appcontract.ReasonBadRequest)
			writeError(w, http.StatusBadRequest, `the body must be JSON: {"step": "scan"|"fix"}`)
			return
		}
	}
	if req.Step == "" {
		req.Step = appcontract.StepScan
	}
	perms, ok := StepPermissions[req.Step]
	if !ok {
		refuse(nil, appcontract.ReasonBadRequest)
		writeError(w, http.StatusBadRequest, `unknown step; use "scan" or "fix"`)
		return
	}

	who := claims.Repository
	if claims.RepositoryID <= 0 {
		s.logf("token: refused %s: no repository_id", who)
		refuse(nil, appcontract.ReasonNoRepository)
		writeError(w, http.StatusForbidden, "the token names no repository")
		return
	}
	if refusedEvents[claims.EventName] {
		s.logf("token: refused %s: event %s", who, claims.EventName)
		refuse(nil, appcontract.ReasonRefusedEvent)
		writeError(w, http.StatusForbidden, "workflows run by "+claims.EventName+" get no token")
		return
	}
	if allowed, limited := stepEvents[req.Step]; limited && !allowed[claims.EventName] {
		s.logf("token: refused %s: step %s from event %s", who, req.Step, claims.EventName)
		refuse(nil, appcontract.ReasonStepEvent)
		writeError(w, http.StatusForbidden, "the "+req.Step+" step runs only from the workflow the app starts")
		return
	}
	in, err := s.store.ForRepository(r.Context(), claims.RepositoryID)
	if err != nil {
		s.logf("token: store: %v", err)
		refuse(nil, appcontract.ReasonStoreError)
		writeError(w, http.StatusInternalServerError, "could not read the installations")
		return
	}
	if in == nil {
		// A webhook can be missed (the service was down) or never sent (a new
		// repository under an "all repositories" installation): ask GitHub. The
		// token GitHub mints is still limited to this repository's id, and
		// GitHub refuses it if the installation does not cover the repository.
		if in, err = s.installationFromGitHub(r, claims.Repository); err != nil {
			s.logf("token: asking GitHub about %s: %v", who, err)
			refuse(nil, appcontract.ReasonGitHubError)
			writeError(w, http.StatusBadGateway, "could not ask GitHub about the installation")
			return
		}
	}
	switch {
	case in == nil:
		s.logf("token: refused %s: not installed", who)
		refuse(nil, appcontract.ReasonNotInstalled)
		writeError(w, http.StatusForbidden, "the app is not installed on this repository")
		return
	case in.Suspended:
		s.logf("token: refused %s: installation %d suspended", who, in.ID)
		refuse(in, appcontract.ReasonSuspended)
		writeError(w, http.StatusForbidden, "the app's installation is suspended")
		return
	case claims.RepositoryOwnerID <= 0 || in.AccountID != claims.RepositoryOwnerID:
		s.logf("token: refused %s: owner %d is not installation %d's account", who, claims.RepositoryOwnerID, in.ID)
		refuse(in, appcontract.ReasonOwnerMismatch)
		writeError(w, http.StatusForbidden, "the repository's owner is not the installation's account")
		return
	}

	if pullEvents[claims.EventName] {
		n := pullNumber(claims.Ref)
		if n == 0 {
			s.logf("token: refused %s: event %s at ref %q, which names no pull request", who, claims.EventName, claims.Ref)
			refuse(in, appcontract.ReasonFork)
			writeError(w, http.StatusForbidden, "the run's ref names no pull request, so it cannot be checked for a fork")
			return
		}
		fork, err := s.pullFromFork(r, in.ID, claims.RepositoryID, claims.Repository, n)
		if err != nil {
			s.logf("token: reading %s#%d: %v", who, n, err)
			refuse(in, appcontract.ReasonGitHubError)
			writeError(w, http.StatusBadGateway, "could not read the pull request from GitHub")
			return
		}
		if fork {
			s.logf("token: refused %s: pull request #%d is from a fork", who, n)
			refuse(in, appcontract.ReasonFork)
			writeError(w, http.StatusForbidden, "runs for pull requests from forks get no token")
			return
		}
	}

	tok, err := s.gh.ScopedInstallationToken(r.Context(), s.app, in.ID, ghapp.TokenScope{
		RepositoryIDs: []int64{claims.RepositoryID}, Permissions: maps.Clone(perms)})
	if err != nil {
		// GitHub's own message only (never a token); it says which permission
		// the installation lacks, for example.
		s.logf("token: GitHub refused %s (installation %d, %s): %v", who, in.ID, req.Step, err)
		refuse(in, appcontract.ReasonGitHubError)
		writeError(w, http.StatusBadGateway, "GitHub did not issue a token")
		return
	}
	s.logf("token: issued for %s (installation %d, %s, event %s)", who, in.ID, req.Step, claims.EventName)
	tokenEvent(appcontract.EventTokenIssued, in, "")
	granted := tok.Permissions
	if len(granted) == 0 {
		granted = perms
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, TokenReply{Token: tok.Token, ExpiresAt: tok.ExpiresAt, Repository: claims.Repository, Permissions: granted})
}
