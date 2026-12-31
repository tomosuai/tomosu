// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"context"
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

	"github.com/tomosuai/tomosu/engine/appcontract"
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
		evs    []sinkEvent
		status = http.StatusOK
		// refetch: the installation's repository selection changed, so
		// the event's list of repositories is not the whole story.
		refetch bool
	)
	switch {
	case event == "ping":
		writeJSON(w, http.StatusOK, map[string]string{"status": "pong"})
		return
	case event == "installation":
		ch, in, setup, evs, err = installationChange(body, s.now())
	case event == "installation_repositories":
		ch, in, setup, evs, err = installationRepositoriesChange(body, s.now())
		if err == nil && ch != nil {
			ch = selectionChanged(ch, in, &refetch)
		}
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
	for _, e := range evs {
		s.emit(e)
	}
	// Work that calls GitHub back is queued only for a delivery seen for
	// the first time, and never holds up the answer.
	switch event {
	case "installation", "installation_repositories":
		s.queueSetup(event, in, setup)
		if refetch {
			s.queueRefetch(in)
		}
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

// installationEvents name the event each installation action is sent as.
var installationEvents = map[string]string{
	"created":                  appcontract.EventInstallationCreated,
	"deleted":                  appcontract.EventInstallationDeleted,
	"suspend":                  appcontract.EventInstallationSuspended,
	"unsuspend":                appcontract.EventInstallationUnsuspended,
	"new_permissions_accepted": appcontract.EventInstallationPermissionsAccepted,
}

// installationChange is the effect of an installation event: created,
// deleted, suspend, unsuspend or new_permissions_accepted. setup lists the
// repositories of a new installation, for setup pull requests; evs are the
// events to send once the change is stored.
func installationChange(body []byte, now time.Time) (ch change, in Installation, setup []Repository, evs []sinkEvent, err error) {
	var ev struct {
		Action       string         `json:"action"`
		Installation ghInstallation `json:"installation"`
		// Present (possibly empty) when GitHub lists the repositories the
		// installation can reach; absent leaves the stored list alone.
		Repositories *[]ghRepo `json:"repositories"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, in, nil, nil, errors.New("unreadable installation payload")
	}
	in = ev.Installation.installation()
	if in.ID <= 0 || in.AccountID <= 0 {
		return nil, in, nil, nil, errNoInstallation
	}
	if name, ok := installationEvents[ev.Action]; ok {
		e := newEvent(name).withInstallation(in)
		if ev.Repositories != nil {
			e = e.withCount(len(*ev.Repositories))
		}
		evs = []sinkEvent{e}
	}
	switch ev.Action {
	case "deleted":
		return func(tx *sql.Tx) error { return deleteInstallation(tx, in.ID) }, in, nil, evs, nil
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
		return nil, in, nil, nil, nil // nothing this service keeps changed
	}
	return func(tx *sql.Tx) error {
		if err := upsertInstallation(tx, in, now); err != nil {
			return err
		}
		if ev.Repositories != nil {
			return replaceRepositories(tx, in.ID, repos(*ev.Repositories))
		}
		return nil
	}, in, setup, evs, nil
}

// installationRepositoriesChange is the effect of repositories being added
// to or removed from an installation. setup lists the added ones; evs are
// one event per repository added or removed.
func installationRepositoriesChange(body []byte, now time.Time) (ch change, in Installation, setup []Repository, evs []sinkEvent, err error) {
	var ev struct {
		Action              string         `json:"action"`
		Installation        ghInstallation `json:"installation"`
		RepositorySelection string         `json:"repository_selection"`
		Added               []ghRepo       `json:"repositories_added"`
		Removed             []ghRepo       `json:"repositories_removed"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, in, nil, nil, errors.New("unreadable installation_repositories payload")
	}
	in = ev.Installation.installation()
	if in.ID <= 0 || in.AccountID <= 0 {
		return nil, in, nil, nil, errNoInstallation
	}
	if ev.RepositorySelection != "" {
		in.Selection = ev.RepositorySelection
	}
	if ev.Action != "added" && ev.Action != "removed" {
		return nil, in, nil, nil, nil
	}
	if ev.Action == "added" {
		setup = repos(ev.Added)
	}
	for _, r := range ev.Added {
		evs = append(evs, newEvent(appcontract.EventRepositoriesAdded).withInstallation(in).withRepo(r.ID, r.FullName))
	}
	for _, r := range ev.Removed {
		evs = append(evs, newEvent(appcontract.EventRepositoriesRemoved).withInstallation(in).withRepo(r.ID, r.FullName))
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
	}, in, setup, evs, nil
}

// selectionChanged wraps ch, an installation_repositories change, to note
// whether the installation's repository selection differs from the stored
// one, read in the same transaction before ch runs. GitHub lists no
// repositories removed when an installation goes from all repositories to
// selected ones (and may list only some when it goes the other way), so
// the stored list is then fetched again from GitHub. With no stored
// installation, a "selected" one is fetched too: the event lists only what
// changed.
func selectionChanged(ch change, in Installation, refetch *bool) change {
	if in.Selection == "" {
		return ch
	}
	return func(tx *sql.Tx) error {
		var prev string
		err := tx.QueryRow(`SELECT repository_selection FROM installations WHERE id=?`, in.ID).Scan(&prev)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			*refetch = in.Selection == "selected"
		case err != nil:
			return err
		default:
			*refetch = prev != in.Selection
		}
		return ch(tx)
	}
}

// maxInstallationRepoPages bounds a refetch: 100 pages of 100 repositories.
// An installation with more is left as the webhooks describe it.
const maxInstallationRepoPages = 100

// queueRefetch replaces the stored repositories of installation in with
// the list GitHub gives now, off the request.
func (s *Server) queueRefetch(in Installation) {
	id := in.ID
	s.queue.add("installation repositories", func(ctx context.Context) {
		rs, err := s.gh.InstallationRepositories(ctx, s.app, id, maxInstallationRepoPages)
		if err != nil {
			s.logf("installation %d: listing its repositories after the selection changed: %v", id, err)
			return
		}
		list := make([]Repository, 0, len(rs))
		for _, r := range rs {
			list = append(list, Repository{ID: r.ID, FullName: r.FullName})
		}
		_, err = s.store.apply(ctx, "", s.now(), func(tx *sql.Tx) error {
			// The installation may have been deleted meanwhile: then there
			// is nothing to replace.
			var one int
			if err := tx.QueryRow(`SELECT 1 FROM installations WHERE id=?`, id).Scan(&one); errors.Is(err, sql.ErrNoRows) {
				return nil
			} else if err != nil {
				return err
			}
			return replaceRepositories(tx, id, list)
		})
		if err != nil {
			s.logf("installation %d: storing its repositories: %v", id, err)
			return
		}
		s.logf("installation %d: repository selection %s; %d repositories, from GitHub", id, in.Selection, len(list))
	})
}
