// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

// removingScanner is a scanner that also clears what the app kept, recording
// what it was asked to remove.
type removingScanner struct {
	testScanner
	asked []string
}

func (r *removingScanner) RemoveScans(ctx context.Context, repo, branch, host, by string) (ScanRemoval, error) {
	r.asked = append(r.asked, repo+"|"+branch+"|"+host)
	gone, err := r.store.RemoveAll(repo, branch, host)
	return ScanRemoval{Scans: len(gone), Decisions: 1, OpenPulls: []string{"https://example.invalid/o/app/pull/7"}, PRI: branch == ""}, err
}

func postForget(t *testing.T, base string, v url.Values) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+"/scan/forget", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// Pre-Merge offers to remove a branch, or the whole repository when it has
// several; an earlier scan is removed on its own. Removing a branch or a
// repository goes through the engine's cleanup and says what it cleared,
// including fix pull requests still open on the code host.
func TestRemovingABranchOrRepositoryFromPreMerge(t *testing.T) {
	scans := ghscan.OpenStore(t.TempDir())
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	for _, sc := range []ghscan.Scan{
		{Repo: "o/app", Branch: "main", At: t0},
		{Repo: "o/app", Branch: "main", At: t0.Add(time.Hour)},
		{Repo: "o/app", Branch: "dev", At: t0.Add(2 * time.Hour)},
		{Repo: "o/solo", Branch: "main", At: t0.Add(3 * time.Hour)},
	} {
		if err := scans.Put(sc); err != nil {
			t.Fatal(err)
		}
	}
	b, _, _ := booktest.SetupWith(t, "../..", true, nil)
	rs := &removingScanner{testScanner: testScanner{store: scans}}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Branches: rs})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	page := get(t, srv.URL+"/scan")
	for _, want := range []string{"This branch (main)", "The whole repository (2 branches)", `title="Remove o/solo from`, `title="Remove this earlier scan"`, `name="scope" value="repo"`} {
		if !strings.Contains(page, want) {
			t.Errorf("Pre-Merge lacks %q", want)
		}
	}
	if !strings.Contains(page, "stay open on the code host") {
		t.Error("the confirmation must say open pull requests stay open")
	}

	// An earlier scan goes alone, without the cleanup.
	var earlier string
	for _, sc := range scans.List() {
		if sc.Repo == "o/app" && sc.Branch == "main" && sc.At.Equal(t0) {
			earlier = sc.ID
		}
	}
	postForget(t, srv.URL, url.Values{"format": {"json"}, "scope": {"scan"}, "id": {earlier}, "repo": {"o/app"}, "branch": {"main"}})
	if len(scans.List()) != 3 || len(rs.asked) != 0 {
		t.Fatalf("an earlier scan is removed on its own: %d left, cleanup asked %v", len(scans.List()), rs.asked)
	}

	// A branch.
	code, body := postForget(t, srv.URL, url.Values{"format": {"json"}, "scope": {"branch"}, "repo": {"o/app"}, "branch": {"main"}})
	if code != http.StatusOK || len(rs.asked) != 1 || rs.asked[0] != "o/app|main|" || !strings.Contains(body, "still open on the code host") {
		t.Fatalf("branch: %d %v %s", code, rs.asked, body)
	}
	// The whole repository: every branch.
	postForget(t, srv.URL, url.Values{"format": {"json"}, "scope": {"repo"}, "repo": {"o/app"}, "branch": {"dev"}})
	if rs.asked[1] != "o/app||" || len(scans.List()) != 1 || scans.List()[0].Repo != "o/solo" {
		t.Fatalf("repository: %v, left %+v", rs.asked, scans.List())
	}
}
