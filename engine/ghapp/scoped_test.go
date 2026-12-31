// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghapp_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

func testPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func jwtIssuer(t *testing.T, jwt string) string {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWT: %q", jwt)
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c.Iss
}

// The app's JWT names the client id when there is one (apps made with the
// manifest flow), and otherwise the numeric app id.
func TestJWTIssuer(t *testing.T) {
	p := testPEM(t)
	j, err := (&ghapp.App{ID: 42, ClientID: "Iv1.abc", PEM: p}).JWT(time.Now())
	if err != nil || jwtIssuer(t, j) != "Iv1.abc" {
		t.Fatalf("client id: %v %q", err, j)
	}
	j, err = (&ghapp.App{ID: 42, PEM: p}).JWT(time.Now())
	if err != nil || jwtIssuer(t, j) != "42" {
		t.Fatalf("app id: %v %q", err, j)
	}
	if _, err := (&ghapp.App{PEM: p}).JWT(time.Now()); err == nil {
		t.Fatal("an app with no id must not sign")
	}
}

func TestScopedInstallationToken(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.Method+" "+r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"token":"ghs_x","expires_at":"2030-01-01T00:00:00Z","permissions":{"contents":"read"},"repositories":[{"id":7,"full_name":"acme/shop"}]}`)
	}))
	defer srv.Close()
	c := ghapp.NewClient(ghapp.HostsFor(srv.URL, ""))
	a := &ghapp.App{ID: 42, PEM: testPEM(t)}
	ctx := context.Background()

	tok, err := c.ScopedInstallationToken(ctx, a, 9, ghapp.TokenScope{RepositoryIDs: []int64{7}, Permissions: map[string]string{"contents": "read"}})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "POST /app/installations/9/access_tokens" || !strings.HasPrefix(gotAuth, "Bearer ") {
		t.Fatalf("request: %s %q", gotPath, gotAuth)
	}
	if ids, _ := gotBody["repository_ids"].([]any); len(ids) != 1 || ids[0] != float64(7) {
		t.Fatalf("repository_ids: %v", gotBody)
	}
	if perms, _ := gotBody["permissions"].(map[string]any); len(perms) != 1 || perms["contents"] != "read" {
		t.Fatalf("permissions: %v", gotBody)
	}
	if tok.Token != "ghs_x" || tok.ExpiresAt.Year() != 2030 || len(tok.Repositories) != 1 || tok.Repositories[0].ID != 7 {
		t.Fatalf("token: %+v", tok)
	}

	// An empty scope would be the whole installation: refused before asking.
	gotPath = ""
	for _, s := range []ghapp.TokenScope{
		{Permissions: map[string]string{"contents": "read"}},
		{RepositoryIDs: []int64{7}},
	} {
		if _, err := c.ScopedInstallationToken(ctx, a, 9, s); err == nil {
			t.Fatalf("scope %+v: want an error", s)
		}
	}
	if _, err := c.ScopedInstallationToken(ctx, a, 0, ghapp.TokenScope{RepositoryIDs: []int64{7}, Permissions: map[string]string{"contents": "read"}}); err == nil {
		t.Fatal("installation 0: want an error")
	}
	if gotPath != "" {
		t.Fatalf("an invalid scope reached GitHub: %s", gotPath)
	}
}

// Listing an installation's repositories takes a metadata-only token for the
// whole installation, follows pages, and refuses to return a partial list.
func TestInstallationRepositories(t *testing.T) {
	const total = 230
	var tokenBody map[string]any
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/9/access_tokens":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &tokenBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"ghs_list","expires_at":"2030-01-01T00:00:00Z"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/installation/repositories" && r.Header.Get("Authorization") == "Bearer ghs_list":
			pages++
			var page, per int
			_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
			_, _ = fmt.Sscan(r.URL.Query().Get("per_page"), &per)
			var rs []map[string]any
			for i := (page - 1) * per; i < min(page*per, total); i++ {
				rs = append(rs, map[string]any{"id": 1000 + i, "full_name": fmt.Sprintf("acme/r%d", i)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": total, "repositories": rs})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := ghapp.NewClient(ghapp.HostsFor(srv.URL, ""))
	a := &ghapp.App{ID: 42, PEM: testPEM(t)}
	ctx := context.Background()

	rs, err := c.InstallationRepositories(ctx, a, 9, 10)
	if err != nil || len(rs) != total || rs[0].ID != 1000 || rs[total-1].FullName != fmt.Sprintf("acme/r%d", total-1) || pages != 3 {
		t.Fatalf("%d repositories, %d pages, %v", len(rs), pages, err)
	}
	if _, ok := tokenBody["repository_ids"]; ok || !reflect.DeepEqual(tokenBody["permissions"], map[string]any{"metadata": "read"}) {
		t.Fatalf("token request %v", tokenBody)
	}
	if rs, err := c.InstallationRepositories(ctx, a, 9, 2); err == nil || rs != nil {
		t.Fatalf("past the page limit: %d repositories, %v", len(rs), err)
	}
	if _, err := c.InstallationRepositories(ctx, a, 0, 10); err == nil {
		t.Fatal("installation 0: want an error")
	}
}
