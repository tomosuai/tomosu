// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghapp_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
)

func TestAppName(t *testing.T) {
	if n := ghapp.AppName("", "your-org", "Tomosu"); n != "Tomosu for your-org" {
		t.Fatalf("org name: %q", n)
	}
	if n := ghapp.AppName("  Reliability bot ", "acme", "Tomosu"); n != "Reliability bot" {
		t.Fatalf("given name: %q", n)
	}
	if n := ghapp.AppName("", "", "Tomosu"); !strings.HasPrefix(n, "Tomosu engine ") || len(n) != len("Tomosu engine ")+6 {
		t.Fatalf("personal default: %q", n)
	}
	if n := ghapp.AppName("", "a-very-long-organisation-name-indeed", "Tomosu"); len(n) > 34 {
		t.Fatalf("too long: %q", n)
	}
}

func TestManifest(t *testing.T) {
	m := ghapp.NewManifest("tomosu engine", "http://127.0.0.1:7600", "http://127.0.0.1:7600")
	if b, _ := json.Marshal(m); strings.Contains(string(b), "hook_attributes") {
		t.Fatalf("the manifest must not describe a webhook (GitHub rejects private or missing addresses): %s", b)
	}
	if !m.SetupOnUpdate {
		t.Fatal("GitHub must come back to the console after the repositories are changed")
	}
	if m.Public {
		t.Fatalf("private app without webhook: %+v", m)
	}
	if m.DefaultPermissions["contents"] != "write" || m.DefaultPermissions["pull_requests"] != "write" || m.DefaultPermissions["metadata"] != "read" {
		t.Fatalf("permissions: %v", m.DefaultPermissions)
	}
	if len(m.DefaultPermissions) != 3 {
		t.Fatalf("ask for nothing more than needed: %v", m.DefaultPermissions)
	}
	joined := strings.Join(m.CallbackURLs, " ")
	if !strings.Contains(joined, "http://127.0.0.1:7600/auth/github/callback") || !strings.Contains(joined, "http://127.0.0.1:"+ghapp.CLIPort+"/auth/github/callback") {
		t.Fatalf("callbacks: %v", m.CallbackURLs)
	}
	h := ghapp.DefaultHosts
	if u := h.NewURL("acme", "s1"); u != "https://github.com/organizations/acme/settings/apps/new?state=s1" {
		t.Fatal(u)
	}
	if u := h.NewURL("", "s1"); u != "https://github.com/settings/apps/new?state=s1" {
		t.Fatal(u)
	}
}

func TestFlowAgainstFakeGitHub(t *testing.T) {
	gh := ghtest.New()
	defer gh.Close()
	gh.Repos = []ghtest.Repo{{FullName: "acme/shop", Push: true}, {FullName: "acme/docs", Admin: true}}
	ctx := context.Background()
	cl := ghapp.NewClient(gh.Hosts())
	a, err := cl.Convert(ctx, "manifest-code", "http://127.0.0.1:7600/")
	if err != nil {
		t.Fatal(err)
	}
	if a.Base != "http://127.0.0.1:7600" || a.Owner != "acme" || a.Web != gh.URL {
		t.Fatalf("app: %+v", a)
	}
	if _, err := a.JWT(time.Now()); err != nil {
		t.Fatalf("jwt: %v", err)
	}
	tok, err := cl.Exchange(ctx, a, gh.Code(), "http://x/cb")
	if err != nil || tok.Access == "" || tok.Expires.IsZero() {
		t.Fatalf("exchange: %v %+v", err, tok)
	}
	if _, err := cl.Exchange(ctx, a, "bogus", "http://x/cb"); err == nil {
		t.Fatal("a wrong code must fail")
	}
	u, err := cl.Me(ctx, tok.Access)
	if err != nil || u.Login != "octo" {
		t.Fatalf("me: %v %+v", err, u)
	}
	repos, err := cl.Repos(ctx, tok.Access)
	if err != nil || len(repos) != 2 || !repos[1].Push || !repos[1].Admin {
		t.Fatalf("repos (admin implies push): %v %+v", err, repos)
	}
	if _, err := cl.StartDevice(ctx, a); err == nil || !strings.Contains(err.Error(), "Device Flow") {
		t.Fatalf("device flow off must explain how to turn it on: %v", err)
	}
	gh.DeviceFlow = true
	d, err := cl.StartDevice(ctx, a)
	if err != nil || d.UserCode == "" {
		t.Fatal(err)
	}
	if tok, err = cl.PollDevice(ctx, a, d); err != nil || tok.Access == "" {
		t.Fatalf("device: %v", err)
	}
	if nt, err := cl.Refresh(ctx, a, tok); err != nil || nt.Access == tok.Access {
		t.Fatalf("refresh: %v", err)
	}
}

func TestStoreKeepsKeysPrivate(t *testing.T) {
	dir := t.TempDir()
	st := ghapp.OpenStore(dir)
	if st.App() != nil || st.Login() != nil {
		t.Fatal("empty store")
	}
	if err := st.SaveApp(&ghapp.App{Slug: "s", ClientID: "c", PEM: "p"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveLogin(&ghapp.Login{User: ghapp.User{Login: "octo"}, Token: ghapp.Token{Access: "t"}}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"state.db"} {
		fi, err := os.Stat(filepath.Join(dir, "state", f))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s must be readable by the engine's user only: %v %v", f, err, fi.Mode())
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "state")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the state folder must be private: %v %v", err, fi.Mode())
	}
	if err := st.Logout(); err != nil || st.Login() != nil {
		t.Fatal("logout")
	}
	if err := st.Disconnect(); err != nil || st.App() != nil {
		t.Fatal("disconnect")
	}
}

func TestNormalizeRepo(t *testing.T) {
	for in, want := range map[string]string{
		"acme/shop":                          "acme/shop",
		"https://github.com/acme/shop.git":   "acme/shop",
		"git@github.com:acme/shop.git":       "acme/shop",
		"https://github.com/acme/shop/tree/": "acme/shop",
	} {
		if got := ghapp.NormalizeRepo(in, "https://github.com"); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestAnOlderGitHubFolderIsImportedOnce(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "github", "apps"), 0o700)
	os.WriteFile(filepath.Join(dir, "github", "app.json"), []byte(`{"id":5,"slug":"s","client_id":"c","owner":"acme"}`), 0o600)
	os.WriteFile(filepath.Join(dir, "github", "apps", "5.json"), []byte(`{"id":5,"slug":"s","client_id":"c","owner":"acme"}`), 0o600)
	os.WriteFile(filepath.Join(dir, "github", "user.json"), []byte(`{"user":{"login":"octo"},"token":{"access_token":"t"}}`), 0o600)
	st := ghapp.OpenStore(dir)
	if a := st.App(); a == nil || a.Slug != "s" {
		t.Fatalf("%+v", a)
	}
	if l := st.Login(); l == nil || l.User.Login != "octo" {
		t.Fatalf("%+v", l)
	}
	if a := st.KnownFor("ACME"); a == nil || a.ID != 5 {
		t.Fatalf("known apps: %+v", a)
	}
	if _, err := os.Stat(filepath.Join(dir, "github", "user.json.migrated")); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
	if err := st.Forget(5); err != nil || st.KnownByID(5) != nil {
		t.Fatal("forget")
	}
}
