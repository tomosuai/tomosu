// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package ghtest is a small stand-in for GitHub (web and API on one server),
// for tests and the try-it guides. It covers the app manifest conversion,
// user sign-in (web and device flow), the signed-in user, and the
// repositories the app is installed on.
package ghtest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// Repo is a repository the fake app is installed on, with the signed-in
// user's permissions.
type Repo struct {
	FullName    string
	Private     bool
	Push, Admin bool
	// NoApp: the repository exists, but the app is not installed on it.
	NoApp bool
}

// Fake is a fake GitHub.
type Fake struct {
	*httptest.Server
	mu sync.Mutex
	// User is who signs in.
	User ghapp.User
	// Repos are the repositories the app is installed on.
	Repos []Repo
	// Owner owns the created app; OwnerType is "Organization" (default) or
	// "User".
	Owner, OwnerType string
	// installSignIn: the app asks GitHub to sign people in on install.
	installSignIn bool
	// PublicURL is the address browsers use, when it differs from URL.
	PublicURL string
	// DeviceFlow enables sign-in with a code.
	DeviceFlow bool
	// Calls counts requests by path, for assertions.
	Calls map[string]int
	// AppGone: the app was deleted on GitHub. NotInstalled: it has no
	// installation yet.
	AppGone, NotInstalled bool
	PEM                   string
	setup                 string
	// Files are each repository's files on its default branch ("main"),
	// set with AddFile.
	files map[string]map[string]map[string]string // repo → branch → path → content
	// AutoMergeOff turns off auto-merge in every repository's settings.
	AutoMergeOff bool
	// AutoMergeError makes enabling auto-merge fail, as GitHub does when
	// a branch has no required checks.
	AutoMergeError string
	pulls          map[string][]*Pull
	commits        int
	issued         map[string]bool
	codes          map[string]bool
	devices        map[string]bool
}

// New starts a fake GitHub on a free local port; close it with Close.
func New() *Fake {
	f := newFake()
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// NewAt starts a fake GitHub on addr (host:port), for trying the product by
// hand without a GitHub organisation.
func NewAt(addr string) (*Fake, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	f := newFake()
	f.Server = &httptest.Server{Listener: ln, Config: &http.Server{Handler: http.HandlerFunc(f.serve), ReadHeaderTimeout: 10 * time.Second}}
	f.Server.Start()
	return f, nil
}

func newFake() *Fake {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	p := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	f := &Fake{User: ghapp.User{Login: "octo", ID: 1, Name: "Octo Cat"}, Owner: "acme", PEM: string(p),
		Repos: []Repo{{FullName: "acme/shop", Push: true}},
		Calls: map[string]int{}, issued: map[string]bool{}, codes: map[string]bool{}, devices: map[string]bool{},
		files: map[string]map[string]map[string]string{}, pulls: map[string][]*Pull{}}
	return f
}

// Hosts points the engine at this fake.
func (f *Fake) Hosts() ghapp.Hosts { return ghapp.HostsFor(f.URL+"/api/v3", f.URL) }

// Code returns a sign-in code the fake will accept once, as GitHub would
// hand it to the callback address.
func (f *Fake) Code() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := fmt.Sprintf("code-%d", len(f.codes)+1)
	f.codes[c] = true
	return c
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *Fake) token() string {
	t := fmt.Sprintf("ghu_fake%d", len(f.issued)+1)
	f.issued[t] = true
	return t
}

func (f *Fake) authed(r *http.Request) bool {
	return f.issued[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	f.Calls[p]++
	switch {
	case r.Method == "POST" && strings.HasPrefix(p, "/api/v3/app-manifests/") && strings.HasSuffix(p, "/conversions"):
		writeJSON(w, map[string]any{"id": 42, "slug": "tomosu-test", "name": "tomosu test", "html_url": f.URL + "/apps/tomosu-test",
			"client_id": "Iv1.fake", "client_secret": "fake-secret", "pem": f.PEM, "owner": map[string]any{"login": f.Owner, "type": firstOr(f.OwnerType, "Organization")}})
	case r.Method == "POST" && (strings.HasSuffix(p, "/settings/apps/new")):
		// The browser posts the manifest here; GitHub would show a page and
		// then send the user to redirect_url with a code.
		var m ghapp.Manifest
		_ = json.Unmarshal([]byte(r.FormValue("manifest")), &m)
		f.setup = m.SetupURL
		if m.RequestOAuth && len(m.CallbackURLs) > 0 {
			// GitHub signs the person in while they install and returns to
			// the first callback address instead of the setup address.
			f.setup = m.CallbackURLs[0]
			f.installSignIn = true
		}
		http.Redirect(w, r, m.RedirectURL+"?code=manifest-code&state="+r.URL.Query().Get("state"), http.StatusFound)
	case r.Method == "GET" && p == "/login/oauth/authorize":
		// Approve at once and go back to the redirect address.
		c := fmt.Sprintf("code-%d", len(f.codes)+1)
		f.codes[c] = true
		http.Redirect(w, r, r.URL.Query().Get("redirect_uri")+"?code="+c+"&state="+r.URL.Query().Get("state"), http.StatusFound)
	case r.Method == "POST" && p == "/login/device/code":
		if !f.DeviceFlow {
			http.Error(w, `{"error":"device_flow_disabled"}`, http.StatusBadRequest)
			return
		}
		f.devices["dev-1"] = true
		writeJSON(w, map[string]any{"device_code": "dev-1", "user_code": "ABCD-1234", "verification_uri": f.URL + "/login/device", "expires_in": 60, "interval": 1})
	case r.Method == "POST" && p == "/login/oauth/access_token":
		_ = r.ParseForm()
		switch {
		case r.Form.Get("grant_type") == "refresh_token":
			writeJSON(w, map[string]any{"access_token": f.token(), "refresh_token": "r2", "expires_in": 28800})
		case r.Form.Get("device_code") != "":
			if !f.devices[r.Form.Get("device_code")] {
				writeJSON(w, map[string]any{"error": "expired_token"})
				return
			}
			writeJSON(w, map[string]any{"access_token": f.token(), "refresh_token": "r1", "expires_in": 28800})
		case f.codes[r.Form.Get("code")]:
			delete(f.codes, r.Form.Get("code"))
			writeJSON(w, map[string]any{"access_token": f.token(), "refresh_token": "r1", "expires_in": 28800})
		default:
			writeJSON(w, map[string]any{"error": "bad_verification_code"})
		}
	case r.Method == "GET" && strings.HasPrefix(p, "/apps/") && strings.HasSuffix(p, "/installations/new"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var names []string
		for _, rp := range f.Repos {
			names = append(names, rp.FullName)
		}
		fmt.Fprintf(w, `<!doctype html><body style="font:16px system-ui;margin:40px"><h1>Fake GitHub</h1><p>Install the app on: %s</p><p><a href="%s">Install</a></p></body>`,
			html.EscapeString(strings.Join(names, ", ")), html.EscapeString(f.setup+f.installCode()))
	case r.Method == "POST" && p == "/api/graphql":
		f.graphql(w, r)
	case r.Method == "GET" && strings.HasPrefix(p, "/api/v3/repos/") && strings.HasSuffix(p, "/installation"):
		writeJSON(w, map[string]any{"id": 7})
	case r.Method == "POST" && p == "/api/v3/app/installations/7/access_tokens":
		writeJSON(w, map[string]any{"token": f.token()})
	case strings.HasPrefix(p, "/api/v3/users/"):
		// Public account lookup: the app's owner and the signed-in user.
		name := strings.TrimPrefix(p, "/api/v3/users/")
		switch {
		case strings.EqualFold(name, f.Owner):
			writeJSON(w, map[string]any{"login": f.Owner, "type": firstOr(f.OwnerType, "Organization")})
		case strings.EqualFold(name, f.User.Login):
			writeJSON(w, map[string]any{"login": f.User.Login, "type": "User"})
		default:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		}
	case !strings.HasPrefix(p, "/api/v3/") && strings.Contains(p, "/pull/"):
		f.pullPage(w, r)
	case !strings.HasPrefix(p, "/api/v3/"):
		http.NotFound(w, r)
	case r.Method == "GET" && strings.HasPrefix(p, "/api/v3/repos/") && r.Header.Get("Authorization") == "":
		// Public repositories can be read without signing in; private ones
		// look like they do not exist, as on GitHub.
		if !f.public(strings.TrimPrefix(p, "/api/v3/repos/")) {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		f.repoAPI(w, r, strings.TrimPrefix(p, "/api/v3/repos/"))
	case r.Method == "GET" && p == "/api/v3/app":
		// The app checks itself with its JWT.
		if f.AppGone || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, `{"message":"Integration not found"}`, http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{"id": 42, "slug": "tomosu-test"})
	case r.Method == "GET" && p == "/api/v3/app/installations":
		var is []any
		if !f.NotInstalled {
			is = append(is, map[string]any{"id": 7})
		}
		writeJSON(w, is)
	case !f.authed(r):
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
	case p == "/api/v3/user":
		writeJSON(w, f.User)
	case p == "/api/v3/user/installations":
		writeJSON(w, map[string]any{"installations": []any{map[string]any{"id": 7}}})
	case p == "/api/v3/user/installations/7/repositories":
		var rs []any
		for _, r := range f.Repos {
			if r.NoApp {
				continue
			}
			rs = append(rs, map[string]any{"full_name": r.FullName, "private": r.Private, "permissions": map[string]bool{"push": r.Push, "admin": r.Admin}})
		}
		writeJSON(w, map[string]any{"repositories": rs})
	case strings.HasPrefix(p, "/api/v3/repos/"):
		f.repoAPI(w, r, strings.TrimPrefix(p, "/api/v3/repos/"))
	default:
		http.NotFound(w, r)
	}
}

func firstOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// installCode is the query GitHub adds when it sends the person back after
// installing: with sign-in on install, a sign-in code too.
func (f *Fake) installCode() string {
	q := "?installation_id=7&setup_action=install"
	if f.installSignIn {
		c := fmt.Sprintf("code-%d", len(f.codes)+1)
		f.codes[c] = true
		q += "&code=" + c
	}
	return q
}

// public says whether the repository in an API path is public.
func (f *Fake) public(rest string) bool {
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		return false
	}
	rp := f.repo(parts[0] + "/" + parts[1])
	return rp != nil && !rp.Private
}
