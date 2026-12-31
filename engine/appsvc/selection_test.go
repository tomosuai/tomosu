// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"testing"
)

// installAll installs 7 on acme for all repositories, listing A and B.
func (e *env) installAll() {
	e.t.Helper()
	in := installation(7, ownerID, "acme")
	in["repository_selection"] = "all"
	code, body := e.webhook("installation", map[string]any{"action": "created", "installation": in,
		"repositories": []any{repo(repoA, "acme/shop"), repo(repoB, "acme/api")}})
	if code != http.StatusOK {
		e.t.Fatalf("install: %d %s", code, body)
	}
	e.srv.queue.wait()
}

// selectionEvent is installation_repositories for installation 7, with
// this selection, adding and removing nothing (as GitHub sends when an
// installation goes from all repositories to selected ones).
func selectionEvent(action, selection string, added ...any) map[string]any {
	in := installation(7, ownerID, "acme")
	in["repository_selection"] = selection
	if added == nil {
		added = []any{}
	}
	return map[string]any{"action": action, "installation": in, "repository_selection": selection,
		"repositories_added": added, "repositories_removed": []any{}}
}

func (e *env) stored(id int64) []Repository {
	e.t.Helper()
	rs, err := e.srv.store.Repositories(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return rs
}

// From all repositories to selected ones, GitHub lists none removed: the
// service asks GitHub for the installation's repositories and keeps that
// list instead.
func TestSelectionAllToSelectedRefetches(t *testing.T) {
	e := newEnv(t)
	e.installAll()
	e.gh.mu.Lock()
	e.gh.instRepos = []map[string]any{repo(repoA, "acme/shop")}
	e.gh.mu.Unlock()
	if code, body := e.webhook("installation_repositories", selectionEvent("removed", "selected"), "d-selection"); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	e.srv.queue.wait()
	if got, want := e.stored(7), []Repository{{ID: repoA, FullName: "acme/shop"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("stored %v, want %v", got, want)
	}
	in, _ := e.srv.store.Installation(context.Background(), 7)
	if in == nil || in.Selection != "selected" {
		t.Fatalf("installation %+v", in)
	}
	// The listing token covers the installation (a token for some
	// repositories would list only those) and reads metadata only.
	calls := e.gh.calls()
	if len(calls) != 1 || len(calls[0].Body.RepositoryIDs) != 0 || !reflect.DeepEqual(calls[0].Body.Permissions, map[string]string{"metadata": "read"}) {
		t.Fatalf("token requests %+v", calls)
	}
	// B is no longer covered: the store does not claim it.
	if in, _ := e.srv.store.ForRepository(context.Background(), repoB); in != nil {
		t.Errorf("acme/api still maps to installation %d", in.ID)
	}
	// A redelivery changes nothing and lists nothing again.
	e.webhook("installation_repositories", selectionEvent("removed", "selected"), "d-selection")
	e.srv.queue.wait()
	e.gh.mu.Lock()
	pages := e.gh.listPages
	e.gh.mu.Unlock()
	if pages != 1 {
		t.Errorf("%d pages listed, want 1", pages)
	}
}

// Back to all repositories is a change too; the same selection again is not.
func TestSelectionUnchangedDoesNotRefetch(t *testing.T) {
	e := newEnv(t)
	e.install() // selected, A and B
	e.gh.mu.Lock()
	e.gh.instRepos = []map[string]any{}
	e.gh.mu.Unlock()
	e.webhook("installation_repositories", selectionEvent("added", "selected", repo(103, "acme/ghost")))
	e.srv.queue.wait()
	e.gh.mu.Lock()
	pages := e.gh.listPages
	e.gh.mu.Unlock()
	if pages != 0 {
		t.Fatalf("listed %d pages for an unchanged selection", pages)
	}
	if got := e.stored(7); len(got) != 3 {
		t.Fatalf("stored %v", got)
	}

	// selected -> all: listed again, with pagination.
	var many []map[string]any
	for i := range 150 {
		many = append(many, repo(int64(1000+i), fmt.Sprintf("acme/r%d", i)))
	}
	e.gh.mu.Lock()
	e.gh.instRepos = many
	e.gh.mu.Unlock()
	e.webhook("installation_repositories", selectionEvent("added", "all", repo(1000, "acme/r0")))
	e.srv.queue.wait()
	got := e.stored(7)
	if len(got) != 150 || got[0].ID != 1000 || got[149].ID != 1149 {
		t.Fatalf("stored %d repositories (%v…)", len(got), got[:min(3, len(got))])
	}
	e.gh.mu.Lock()
	pages = e.gh.listPages
	e.gh.mu.Unlock()
	if pages != 2 {
		t.Errorf("%d pages listed, want 2", pages)
	}
}

// When GitHub cannot list the repositories, the store keeps what the
// webhooks said.
func TestSelectionRefetchFails(t *testing.T) {
	e := newEnv(t)
	e.installAll()
	// instRepos nil: GitHub answers 404.
	e.webhook("installation_repositories", selectionEvent("removed", "selected"))
	e.srv.queue.wait()
	if got := e.stored(7); len(got) != 2 {
		t.Fatalf("stored %v after a failed listing", got)
	}
	in, _ := e.srv.store.Installation(context.Background(), 7)
	if in == nil || in.Selection != "selected" {
		t.Fatalf("installation %+v", in)
	}
}

// An installation the store has never seen, with selected repositories:
// the event lists only what changed, so the whole list is fetched.
func TestSelectionUnknownInstallationRefetches(t *testing.T) {
	e := newEnv(t)
	e.gh.mu.Lock()
	e.gh.instRepos = []map[string]any{repo(repoA, "acme/shop"), repo(repoB, "acme/api")}
	e.gh.mu.Unlock()
	e.webhook("installation_repositories", selectionEvent("added", "selected", repo(repoB, "acme/api")))
	e.srv.queue.wait()
	if got := e.stored(7); len(got) != 2 {
		t.Fatalf("stored %v", got)
	}
}
