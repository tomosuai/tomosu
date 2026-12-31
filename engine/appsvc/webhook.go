// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxWebhookBody is the largest payload GitHub sends (25 MiB); anything
// larger is not from GitHub and is refused before it is read in full.
const maxWebhookBody = 25 << 20

// ValidSignature reports whether header (X-Hub-Signature-256, "sha256=<hex>")
// is the HMAC-SHA256 of body under secret. The comparison is constant-time.
func ValidSignature(secret, body []byte, header string) bool {
	hexSig, ok := strings.CutPrefix(header, "sha256=")
	if !ok || len(secret) == 0 {
		return false
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	m := hmac.New(sha256.New, secret)
	m.Write(body)
	return hmac.Equal(got, m.Sum(nil))
}

type ghAccount struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
	Type  string `json:"type"`
}

type ghInstallation struct {
	ID                  int64     `json:"id"`
	Account             ghAccount `json:"account"`
	RepositorySelection string    `json:"repository_selection"`
	SuspendedAt         *string   `json:"suspended_at"`
}

type ghRepo struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
}

func repos(rs []ghRepo) []Repository {
	out := make([]Repository, 0, len(rs))
	for _, r := range rs {
		out = append(out, Repository{ID: r.ID, FullName: r.FullName})
	}
	return out
}

func (g ghInstallation) installation() Installation {
	return Installation{ID: g.ID, AccountID: g.Account.ID, Login: g.Account.Login, AccountType: g.Account.Type,
		Suspended: g.SuspendedAt != nil && *g.SuspendedAt != "", Selection: g.RepositorySelection}
}

// queuedEvents are answered 202: what they ask for, if anything, runs off
// the request. pull_request and push need nothing from the service: the
// workflow in the repository does that work.
var queuedEvents = map[string]bool{"pull_request": true, "check_run": true, "issue_comment": true, "push": true}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload too large")
			return
		}
		writeError(w, http.StatusBadRequest, "could not read the payload")
		return
	}
	// The signature is checked before anything in the payload is read.
	if !ValidSignature(s.cfg.WebhookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		writeError(w, http.StatusUnauthorized, "missing or invalid signature")
		return
	}
	event := r.Header.Get("X-GitHub-Event")
	delivery := r.Header.Get("X-GitHub-Delivery")
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct == "application/x-www-form-urlencoded" {
		v, err := url.ParseQuery(string(body))
		if err != nil {
			writeError(w, http.StatusBadRequest, "unreadable form payload")
			return
		}
		body = []byte(v.Get("payload"))
	}

	var (
		ch     change
		setup  []Repository
		in     Installation
		status = http.StatusOK
	)
	switch {
	case event == "ping":
		writeJSON(w, http.StatusOK, map[string]string{"status": "pong"})
		return
	case event == "installation":
		ch, in, setup, err = installationChange(body, s.now())
	case event == "installation_repositories":
		ch, in, setup, err = installationRepositoriesChange(body, s.now())
	case queuedEvents[event]:
		status = http.StatusAccepted
	default:
		status = http.StatusAccepted
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fresh, err := s.store.apply(r.Context(), delivery, s.now(), ch)
	if err != nil {
		s.logf("webhook %s: storing failed: %v", event, err)
		writeError(w, http.StatusInternalServerError, "could not store the event")
		return
	}
	if !fresh {
		s.logf("webhook %s: duplicate delivery ignored", event)
		writeJSON(w, http.StatusOK, map[string]string{"status": "duplicate"})
		return
	}
	s.logf("webhook %s", event)
	// Work that calls GitHub back is queued only for a delivery seen for
	// the first time, and never holds up the answer.
	switch event {
	case "installation", "installation_repositories":
		s.queueSetup(event, in, setup)
	case "check_run":
		s.queueCheckRun(body)
	case "issue_comment":
		s.queueIssueComment(body)
	}
	if status == http.StatusAccepted {
		writeJSON(w, status, map[string]string{"status": "accepted"})
		return
	}
	writeJSON(w, status, map[string]string{"status": "ok"})
}

var errNoInstallation = errors.New("the payload has no installation or account")

// installationChange is the effect of an installation event: created,
// deleted, suspend, unsuspend or new_permissions_accepted. setup lists the
// repositories of a new installation, for setup pull requests.
func installationChange(body []byte, now time.Time) (ch change, in Installation, setup []Repository, err error) {
	var ev struct {
		Action       string         `json:"action"`
		Installation ghInstallation `json:"installation"`
		// Present (possibly empty) when GitHub lists the repositories the
		// installation can reach; absent leaves the stored list alone.
		Repositories *[]ghRepo `json:"repositories"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, in, nil, errors.New("unreadable installation payload")
	}
	in = ev.Installation.installation()
	if in.ID <= 0 || in.AccountID <= 0 {
		return nil, in, nil, errNoInstallation
	}
	switch ev.Action {
	case "deleted":
		return func(tx *sql.Tx) error { return deleteInstallation(tx, in.ID) }, in, nil, nil
	case "suspend":
		in.Suspended = true
	case "unsuspend":
		in.Suspended = false
	case "created":
		if ev.Repositories != nil {
			setup = repos(*ev.Repositories)
		}
	case "new_permissions_accepted":
	default:
		return nil, in, nil, nil // nothing this service keeps changed
	}
	return func(tx *sql.Tx) error {
		if err := upsertInstallation(tx, in, now); err != nil {
			return err
		}
		if ev.Repositories != nil {
			return replaceRepositories(tx, in.ID, repos(*ev.Repositories))
		}
		return nil
	}, in, setup, nil
}

// installationRepositoriesChange is the effect of repositories being added
// to or removed from an installation. setup lists the added ones.
func installationRepositoriesChange(body []byte, now time.Time) (ch change, in Installation, setup []Repository, err error) {
	var ev struct {
		Action              string         `json:"action"`
		Installation        ghInstallation `json:"installation"`
		RepositorySelection string         `json:"repository_selection"`
		Added               []ghRepo       `json:"repositories_added"`
		Removed             []ghRepo       `json:"repositories_removed"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, in, nil, errors.New("unreadable installation_repositories payload")
	}
	in = ev.Installation.installation()
	if in.ID <= 0 || in.AccountID <= 0 {
		return nil, in, nil, errNoInstallation
	}
	if ev.RepositorySelection != "" {
		in.Selection = ev.RepositorySelection
	}
	if ev.Action != "added" && ev.Action != "removed" {
		return nil, in, nil, nil
	}
	if ev.Action == "added" {
		setup = repos(ev.Added)
	}
	return func(tx *sql.Tx) error {
		// The installation itself is refreshed too, so a missed "created"
		// does not leave its repositories without an owner.
		if err := upsertInstallation(tx, in, now); err != nil {
			return err
		}
		if err := addRepositories(tx, in.ID, repos(ev.Added)); err != nil {
			return err
		}
		return removeRepositories(tx, in.ID, repos(ev.Removed))
	}, in, setup, nil
}
