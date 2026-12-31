// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package ghapp connects the engine to GitHub through a GitHub App that the
// customer owns. The app is created in the customer's own account or
// organisation with GitHub's manifest flow ("Connect GitHub" in the console,
// or `connect github`), and its keys come back only to the engine: they are
// stored in the data folder, readable by the engine only, and never sent to
// Tomosu. The app asks only for what Accept needs (repository contents and
// pull requests, read and write; metadata, read) and has its webhook off,
// so GitHub sends nothing anywhere.
//
// People then sign in with GitHub. A signed-in user's token is limited to
// what both the app and the user may do, and expires (8 hours, refreshable).
package ghapp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/safehttp"
	"github.com/tomosuai/tomosu/engine/state"
)

// Hosts says where GitHub is: github.com, or a GitHub Enterprise Server.
type Hosts struct {
	Web string // https://github.com
	API string // https://api.github.com
}

// DefaultHosts is github.com.
var DefaultHosts = Hosts{Web: "https://github.com", API: "https://api.github.com"}

// HostsFor derives the web address from an API address (GitHub Enterprise
// Server serves the API under /api/v3). Empty values mean github.com.
func HostsFor(api, web string) Hosts {
	h := DefaultHosts
	if api != "" {
		h.API = strings.TrimRight(api, "/")
		if web == "" && h.API != DefaultHosts.API {
			h.Web = strings.TrimSuffix(h.API, "/api/v3")
		}
	}
	if web != "" {
		h.Web = strings.TrimRight(web, "/")
	}
	return h
}

// Permissions the app asks for: exactly what opening a fix pull request needs.
var Permissions = map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}

// CLIPort is the fixed local port `login github` listens on for the sign-in
// redirect; it is registered as one of the app's callback addresses.
const CLIPort = "7699"

// Manifest is the app description sent to GitHub.
type Manifest struct {
	Name               string            `json:"name"`
	URL                string            `json:"url"`
	Description        string            `json:"description"`
	HookAttributes     map[string]any    `json:"hook_attributes,omitempty"`
	RedirectURL        string            `json:"redirect_url"`
	CallbackURLs       []string          `json:"callback_urls"`
	SetupURL           string            `json:"setup_url"`
	Public             bool              `json:"public"`
	DefaultPermissions map[string]string `json:"default_permissions"`
	DefaultEvents      []string          `json:"default_events"`
	RequestOAuth       bool              `json:"request_oauth_on_install"`
	SetupOnUpdate      bool              `json:"setup_on_update"`
}

// AppName is the app's name on GitHub when none is given: "Tomosu for
// <org>" when an organisation is named (what people then see on GitHub's
// "Authorize" page), otherwise the product name with a short random suffix,
// because app names are unique across all of GitHub. At most 34 characters.
func AppName(given, org, product string) string {
	n := strings.TrimSpace(given)
	if n == "" {
		if org = strings.TrimSpace(org); org != "" {
			n = product + " for " + org
		} else {
			n = product + " engine " + NewState()[:6]
		}
	}
	if len(n) > 34 {
		n = strings.TrimSpace(n[:34])
	}
	return n
}

// NewManifest describes the customer's app. base is where the engine's
// console is reached (for example http://127.0.0.1:7600).
func NewManifest(name, base, homepage string) Manifest {
	base = strings.TrimRight(base, "/")
	return Manifest{
		Name: name, URL: homepage,
		Description: "Opens reliability fix pull requests when someone accepts a finding in your own engine. Created by your engine; its keys stay with it.",
		// No webhook: hook_attributes is left out entirely, so the app has no
		// webhook and GitHub sends no events anywhere. (GitHub rejects a
		// webhook address it cannot reach from the internet, such as
		// 127.0.0.1, even when inactive, and rejects hook_attributes without
		// an address.)
		RedirectURL:  base + "/connect/github/created",
		CallbackURLs: []string{base + "/auth/github/callback", "http://127.0.0.1:" + CLIPort + "/auth/github/callback"},
		SetupURL:     base + "/connect/github/installed",
		Public:       false, DefaultPermissions: Permissions, DefaultEvents: []string{},
		// Come back to the console after installing and also after changing
		// the repositories later; otherwise GitHub stays on its own page.
		SetupOnUpdate: true,
		// Sign the person in while they install, so installing the app and
		// signing in to the console is one step, not two. GitHub then
		// returns to the first callback address with a sign-in code.
		RequestOAuth: true,
	}
}

// NewURL is where the manifest form is posted: an organisation's app
// settings, or the signed-in user's when org is empty.
func (h Hosts) NewURL(org, state string) string {
	p := "/settings/apps/new"
	if org != "" {
		p = "/organizations/" + url.PathEscape(org) + "/settings/apps/new"
	}
	return h.Web + p + "?state=" + url.QueryEscape(state)
}

// App is the customer's app as GitHub returned it. Secret fields are kept in
// the data folder only.
type App struct {
	ID    int64  `json:"id"`
	Slug  string `json:"slug"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
	// OwnerType is "Organization" or "User". A private app can only be
	// installed on the account that owns it.
	OwnerType    string    `json:"owner_type,omitempty"`
	HTMLURL      string    `json:"html_url"`
	ClientID     string    `json:"client_id"`
	ClientSecret string    `json:"client_secret"`
	PEM          string    `json:"pem"`
	Base         string    `json:"base"` // the console address the app calls back to
	Web          string    `json:"web"`
	API          string    `json:"api"`
	CreatedAt    time.Time `json:"created_at"`
}

// Hosts returns where the app lives.
func (a *App) Hosts() Hosts { return HostsFor(a.API, a.Web) }

// InstallURL is where the customer chooses the repositories for the app.
func (a *App) InstallURL() string {
	return a.Hosts().Web + "/apps/" + url.PathEscape(a.Slug) + "/installations/new"
}

// PersonalOwner says the app belongs to a person, not an organisation, so
// GitHub only lets it be installed on that person's own repositories.
func (a *App) PersonalOwner() bool { return a.OwnerType == "User" }

// SettingsURL is the app's own settings page on GitHub.
func (a *App) SettingsURL() string {
	if a.HTMLURL != "" {
		return a.HTMLURL
	}
	return a.Hosts().Web + "/apps/" + url.PathEscape(a.Slug)
}

// Client talks to GitHub.
type Client struct {
	Hosts Hosts
	HTTP  *http.Client
}

// NewClient returns a client for hosts.
func NewClient(h Hosts) *Client {
	return &Client{Hosts: h, HTTP: safehttp.Guard(&http.Client{Timeout: 30 * time.Second})}
}

// Error is a GitHub answer that was not a success.
type Error struct {
	Status int
	Body   string
}

func (e *Error) Error() string {
	b := strings.TrimSpace(e.Body)
	if len(b) > 300 {
		b = b[:300] + "…"
	}
	return fmt.Sprintf("GitHub answered %d: %s", e.Status, b)
}

func (c *Client) send(ctx context.Context, method, url, auth string, form url.Values, in, out any) error {
	var body io.Reader
	ctype := ""
	switch {
	case form != nil:
		body, ctype = strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"
	case in != nil:
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ctype = bytes.NewReader(b), "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode/100 != 2 {
		return &Error{Status: res.StatusCode, Body: string(b)}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// Convert exchanges the code GitHub sends back after the app is created for
// the app's details and keys.
func (c *Client) Convert(ctx context.Context, code, base string) (*App, error) {
	var r struct {
		ID           int64  `json:"id"`
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		HTMLURL      string `json:"html_url"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		PEM          string `json:"pem"`
		Owner        struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	if err := c.send(ctx, "POST", c.Hosts.API+"/app-manifests/"+url.PathEscape(code)+"/conversions", "", nil, nil, &r); err != nil {
		return nil, err
	}
	if r.ClientID == "" || r.PEM == "" {
		return nil, errors.New("GitHub did not return the app's keys")
	}
	return &App{ID: r.ID, Slug: r.Slug, Name: r.Name, Owner: r.Owner.Login, OwnerType: r.Owner.Type, HTMLURL: r.HTMLURL, ClientID: r.ClientID,
		ClientSecret: r.ClientSecret, PEM: r.PEM, Base: strings.TrimRight(base, "/"), Web: c.Hosts.Web, API: c.Hosts.API, CreatedAt: time.Now().UTC()}, nil
}

// Token is a user access token.
type Token struct {
	Access         string    `json:"access_token"`
	Refresh        string    `json:"refresh_token,omitempty"`
	Expires        time.Time `json:"expires,omitempty"`
	RefreshExpires time.Time `json:"refresh_expires,omitempty"`
}

// Expired reports whether the token needs refreshing (a minute early).
func (t *Token) Expired() bool {
	return !t.Expires.IsZero() && time.Now().Add(time.Minute).After(t.Expires)
}

type tokenReply struct {
	AccessToken           string `json:"access_token"`
	RefreshToken          string `json:"refresh_token"`
	ExpiresIn             int    `json:"expires_in"`
	RefreshTokenExpiresIn int    `json:"refresh_token_expires_in"`
	Error                 string `json:"error"`
	ErrorDescription      string `json:"error_description"`
	Interval              int    `json:"interval"`
}

func (r tokenReply) token() *Token {
	t := &Token{Access: r.AccessToken, Refresh: r.RefreshToken}
	if r.ExpiresIn > 0 {
		t.Expires = time.Now().Add(time.Duration(r.ExpiresIn) * time.Second)
	}
	if r.RefreshTokenExpiresIn > 0 {
		t.RefreshExpires = time.Now().Add(time.Duration(r.RefreshTokenExpiresIn) * time.Second)
	}
	return t
}

// AuthorizeURL starts the browser sign-in.
func (a *App) AuthorizeURL(redirect, state string) string {
	q := url.Values{"client_id": {a.ClientID}, "redirect_uri": {redirect}, "state": {state}}
	return a.Hosts().Web + "/login/oauth/authorize?" + q.Encode()
}

// Exchange turns the sign-in code into a user token.
func (c *Client) Exchange(ctx context.Context, a *App, code, redirect string) (*Token, error) {
	var r tokenReply
	err := c.send(ctx, "POST", c.Hosts.Web+"/login/oauth/access_token", "", url.Values{
		"client_id": {a.ClientID}, "client_secret": {a.ClientSecret}, "code": {code}, "redirect_uri": {redirect}}, nil, &r)
	if err != nil {
		return nil, err
	}
	if r.Error != "" || r.AccessToken == "" {
		return nil, fmt.Errorf("GitHub refused the sign-in: %s %s", r.Error, r.ErrorDescription)
	}
	return r.token(), nil
}

// Refresh renews an expired user token.
func (c *Client) Refresh(ctx context.Context, a *App, t *Token) (*Token, error) {
	if t.Refresh == "" {
		return nil, errors.New("the sign-in has expired; sign in again")
	}
	var r tokenReply
	err := c.send(ctx, "POST", c.Hosts.Web+"/login/oauth/access_token", "", url.Values{
		"client_id": {a.ClientID}, "client_secret": {a.ClientSecret}, "grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}}, nil, &r)
	if err != nil {
		return nil, err
	}
	if r.Error != "" || r.AccessToken == "" {
		return nil, fmt.Errorf("the sign-in has expired (%s); sign in again", r.Error)
	}
	return r.token(), nil
}

// DeviceCode is the start of a device sign-in.
type DeviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// StartDevice begins a device sign-in (for a terminal without a browser).
// It needs "Enable Device Flow" ticked in the app's settings.
func (c *Client) StartDevice(ctx context.Context, a *App) (*DeviceCode, error) {
	var d DeviceCode
	if err := c.send(ctx, "POST", c.Hosts.Web+"/login/device/code", "", url.Values{"client_id": {a.ClientID}}, nil, &d); err != nil {
		var ge *Error
		if errors.As(err, &ge) && (ge.Status == 400 || ge.Status == 404) {
			return nil, fmt.Errorf("device sign-in is off for this app: tick \"Enable Device Flow\" in %s, or sign in with a browser", a.SettingsURL())
		}
		return nil, err
	}
	if d.Interval <= 0 {
		d.Interval = 5
	}
	return &d, nil
}

// PollDevice waits until the user has entered the code, or it expires.
func (c *Client) PollDevice(ctx context.Context, a *App, d *DeviceCode) (*Token, error) {
	interval := time.Duration(d.Interval) * time.Second
	deadline := time.Now().Add(time.Duration(max(d.ExpiresIn, 60)) * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		var r tokenReply
		err := c.send(ctx, "POST", c.Hosts.Web+"/login/oauth/access_token", "", url.Values{
			"client_id": {a.ClientID}, "device_code": {d.DeviceCode}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}, nil, &r)
		if err != nil {
			return nil, err
		}
		switch r.Error {
		case "":
			if r.AccessToken != "" {
				return r.token(), nil
			}
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		case "expired_token":
			return nil, errors.New("the code expired; run the command again")
		case "access_denied":
			return nil, errors.New("sign-in was cancelled")
		default:
			return nil, fmt.Errorf("sign-in failed: %s %s", r.Error, r.ErrorDescription)
		}
	}
	return nil, errors.New("the code expired; run the command again")
}

// User is the signed-in person.
type User struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
	Name  string `json:"name"`
}

// Me returns the user a token belongs to.
func (c *Client) Me(ctx context.Context, token string) (*User, error) {
	var u User
	if err := c.send(ctx, "GET", c.Hosts.API+"/user", "Bearer "+token, nil, nil, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// Repo is a repository the user can reach through the app.
type Repo struct {
	FullName string `json:"full_name"`
	Private  bool   `json:"private"`
	Push     bool   `json:"push"`
	Admin    bool   `json:"admin"`
}

// Repos lists the repositories the app is installed on that the user can
// reach, with the user's own permissions on each.
func (c *Client) Repos(ctx context.Context, token string) ([]Repo, error) {
	var inst struct {
		Installations []struct {
			ID int64 `json:"id"`
		} `json:"installations"`
	}
	if err := c.send(ctx, "GET", c.Hosts.API+"/user/installations?per_page=100", "Bearer "+token, nil, nil, &inst); err != nil {
		return nil, err
	}
	var out []Repo
	for _, in := range inst.Installations {
		for page := 1; page <= 10; page++ {
			var rs struct {
				Repositories []struct {
					FullName    string `json:"full_name"`
					Private     bool   `json:"private"`
					Permissions struct {
						Admin bool `json:"admin"`
						Push  bool `json:"push"`
					} `json:"permissions"`
				} `json:"repositories"`
			}
			u := fmt.Sprintf("%s/user/installations/%d/repositories?per_page=100&page=%d", c.Hosts.API, in.ID, page)
			if err := c.send(ctx, "GET", u, "Bearer "+token, nil, nil, &rs); err != nil {
				return nil, err
			}
			for _, r := range rs.Repositories {
				out = append(out, Repo{FullName: r.FullName, Private: r.Private, Push: r.Permissions.Push || r.Permissions.Admin, Admin: r.Permissions.Admin})
			}
			if len(rs.Repositories) < 100 {
				break
			}
		}
	}
	return out, nil
}

// --- the app's own tokens (for background work such as pull request status) ---

// JWT signs a short-lived token proving the engine holds the app's key.
func (a *App) JWT(now time.Time) (string, error) {
	block, _ := pem.Decode([]byte(a.PEM))
	if block == nil {
		return "", errors.New("the app's private key is unreadable")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = k
	} else if k8, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k8.(*rsa.PrivateKey)
		if !ok {
			return "", errors.New("the app's private key is not RSA")
		}
		key = rk
	} else {
		return "", errors.New("the app's private key is unreadable")
	}
	enc := base64.RawURLEncoding
	head := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	// GitHub accepts the client id or the numeric app id as the issuer. An
	// app made with the manifest flow has both and uses the client id; one
	// configured by hand (`app serve`) may give only its id.
	iss := a.ClientID
	if iss == "" && a.ID != 0 {
		iss = strconv.FormatInt(a.ID, 10)
	}
	if iss == "" {
		return "", errors.New("the app has neither a client id nor an app id")
	}
	claims, _ := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": iss})
	signing := head + "." + enc.EncodeToString(claims)
	h := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, h[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// ErrAppGone says GitHub no longer knows the app (it was deleted there, or
// its key was replaced).
var ErrAppGone = errors.New("the app no longer exists on GitHub")

// AppInstalls checks that the app still exists on GitHub and returns how
// many accounts it is installed on.
func (c *Client) AppInstalls(ctx context.Context, a *App) (int, error) {
	jwt, err := a.JWT(time.Now())
	if err != nil {
		return 0, ErrAppGone
	}
	var me struct {
		ID int64 `json:"id"`
	}
	if err := c.send(ctx, "GET", c.Hosts.API+"/app", "Bearer "+jwt, nil, nil, &me); err != nil {
		var e *Error
		if errors.As(err, &e) && (e.Status == http.StatusUnauthorized || e.Status == http.StatusNotFound) {
			return 0, ErrAppGone
		}
		return 0, err
	}
	var inst []struct {
		ID int64 `json:"id"`
	}
	if err := c.send(ctx, "GET", c.Hosts.API+"/app/installations", "Bearer "+jwt, nil, nil, &inst); err != nil {
		return 0, err
	}
	return len(inst), nil
}

// InstallationToken returns a token for the installation that covers repo.
func (c *Client) InstallationToken(ctx context.Context, a *App, repo string) (string, error) {
	jwt, err := a.JWT(time.Now())
	if err != nil {
		return "", err
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	if err := c.send(ctx, "GET", c.Hosts.API+"/repos/"+repo+"/installation", "Bearer "+jwt, nil, nil, &inst); err != nil {
		return "", err
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := c.send(ctx, "POST", fmt.Sprintf("%s/app/installations/%d/access_tokens", c.Hosts.API, inst.ID), "Bearer "+jwt, nil, map[string]any{}, &tok); err != nil {
		return "", err
	}
	return tok.Token, nil
}

// TokenScope narrows an installation token: the repositories it may reach
// (by id) and the permissions it carries. Both must be given: GitHub reads
// an empty scope as everything the installation may do.
type TokenScope struct {
	RepositoryIDs []int64           `json:"repository_ids"`
	Permissions   map[string]string `json:"permissions"`
}

// ScopedToken is an installation token limited to a TokenScope, as GitHub
// granted it. GitHub decides the expiry (one hour at most).
type ScopedToken struct {
	Token        string            `json:"token"`
	ExpiresAt    time.Time         `json:"expires_at"`
	Permissions  map[string]string `json:"permissions"`
	Repositories []struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repositories"`
}

// ScopedInstallationToken asks GitHub for a token of installation id that
// reaches only scope's repositories with only scope's permissions. It
// refuses an empty scope rather than mint a token for the whole
// installation.
func (c *Client) ScopedInstallationToken(ctx context.Context, a *App, id int64, scope TokenScope) (*ScopedToken, error) {
	if id <= 0 {
		return nil, errors.New("no installation id")
	}
	if len(scope.RepositoryIDs) == 0 || len(scope.Permissions) == 0 {
		return nil, errors.New("a scoped token needs at least one repository and one permission")
	}
	jwt, err := a.JWT(time.Now())
	if err != nil {
		return nil, err
	}
	var tok ScopedToken
	if err := c.send(ctx, "POST", fmt.Sprintf("%s/app/installations/%d/access_tokens", c.Hosts.API, id), "Bearer "+jwt, nil, scope, &tok); err != nil {
		return nil, err
	}
	if tok.Token == "" {
		return nil, errors.New("GitHub did not return a token")
	}
	return &tok, nil
}

// InstallationRepositories lists every repository installation id can
// reach (GET /installation/repositories), at most maxPages pages of 100;
// more than that is an error, never a partial list. It mints, for this call
// alone, a token of the installation that can only read metadata: listing
// needs a token for the whole installation, since one limited to some
// repositories would list only those. The token is neither returned nor
// kept.
func (c *Client) InstallationRepositories(ctx context.Context, a *App, id int64, maxPages int) ([]RepoRef, error) {
	if id <= 0 {
		return nil, errors.New("no installation id")
	}
	jwt, err := a.JWT(time.Now())
	if err != nil {
		return nil, err
	}
	var tok ScopedToken
	if err := c.send(ctx, "POST", fmt.Sprintf("%s/app/installations/%d/access_tokens", c.Hosts.API, id), "Bearer "+jwt, nil,
		map[string]any{"permissions": map[string]string{"metadata": "read"}}, &tok); err != nil {
		return nil, err
	}
	if tok.Token == "" {
		return nil, errors.New("GitHub did not return a token")
	}
	var out []RepoRef
	for page := 1; ; page++ {
		if page > maxPages {
			return nil, fmt.Errorf("the installation has more than %d repositories", maxPages*100)
		}
		var r struct {
			TotalCount   int       `json:"total_count"`
			Repositories []RepoRef `json:"repositories"`
		}
		if err := c.API(ctx, http.MethodGet, fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), tok.Token, nil, &r); err != nil {
			return nil, err
		}
		out = append(out, r.Repositories...)
		if len(r.Repositories) < 100 || len(out) >= r.TotalCount {
			return out, nil
		}
	}
}

// RepoInstallation is the app's installation that covers a repository, as
// GitHub reports it.
type RepoInstallation struct {
	ID      int64 `json:"id"`
	Account struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
	SuspendedAt *time.Time `json:"suspended_at"`
}

// RepositoryInstallation asks GitHub which of the app's installations covers
// repo (owner/name). It returns nil, nil when none does.
func (c *Client) RepositoryInstallation(ctx context.Context, a *App, repo string) (*RepoInstallation, error) {
	jwt, err := a.JWT(time.Now())
	if err != nil {
		return nil, err
	}
	var in RepoInstallation
	if err := c.send(ctx, "GET", c.Hosts.API+"/repos/"+repo+"/installation", "Bearer "+jwt, nil, nil, &in); err != nil {
		if IsStatus(err, http.StatusNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if in.ID <= 0 {
		return nil, errors.New("GitHub returned no installation id")
	}
	return &in, nil
}

// --- storage ---

// Store keeps the app and the CLI's sign-in in the engine's state database,
// which only the engine's user can read (see package state). The files an
// older version kept in <data dir>/github (app.json, user.json, apps/) are
// imported once.
type Store struct {
	db  *state.DB
	err error
	old string
	mu  sync.Mutex
}

// OpenStore returns the store under dataDir.
func OpenStore(dataDir string) *Store {
	s := &Store{old: filepath.Join(dataDir, "github")}
	s.db, s.err = state.Open(dataDir)
	if s.err != nil {
		return s
	}
	for _, n := range []string{"app", "user"} {
		_ = s.db.ImportDoc("github/"+n, filepath.Join(s.old, n+".json"))
	}
	if es, err := os.ReadDir(filepath.Join(s.old, "apps")); err == nil {
		for _, e := range es {
			if id, ok := strings.CutSuffix(e.Name(), ".json"); ok {
				_ = s.db.ImportDoc("github/apps/"+id, filepath.Join(s.old, "apps", e.Name()))
			}
		}
	}
	return s
}

// Dir is where the keys are kept, for messages.
func (s *Store) Dir() string {
	if s.db == nil {
		return s.old
	}
	return filepath.Dir(s.db.Path())
}

// DB is the state database, for the console's sessions (nil when it could not
// be opened).
func (s *Store) DB() *state.DB { return s.db }

func (s *Store) write(name string, v any) error {
	if s.err != nil {
		return s.err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return s.db.PutDoc("github/"+name, b)
}

func (s *Store) read(name string, v any) error {
	if s.err != nil {
		return s.err
	}
	b, ok, err := s.db.GetDoc("github/" + name)
	if err != nil {
		return err
	}
	if !ok {
		return os.ErrNotExist
	}
	return json.Unmarshal(b, v)
}

func (s *Store) remove(name string) error {
	if s.err != nil {
		return s.err
	}
	return s.db.DeleteDoc("github/" + name)
}

// App returns the connected app, or nil when GitHub is not connected.
func (s *Store) App() *App {
	s.mu.Lock()
	defer s.mu.Unlock()
	var a App
	if s.read("app", &a) != nil || a.ClientID == "" {
		return nil
	}
	return &a
}

// SaveApp records the connected app.
func (s *Store) SaveApp(a *App) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.remember(a); err != nil {
		return err
	}
	return s.write("app", a)
}

// remember keeps the app among the known apps, so connecting the
// same account again reuses it instead of creating another on GitHub.
func (s *Store) remember(a *App) error {
	if a == nil || a.ID == 0 {
		return nil
	}
	return s.write(fmt.Sprintf("apps/%d", a.ID), a)
}

// Known returns the apps this engine has connected before (the connected
// one included), newest first.
func (s *Store) Known() []App {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []App
	var names []string
	if s.err == nil {
		names, _ = s.db.DocNames("github/apps/")
	}
	for _, n := range names {
		var a App
		if s.read(strings.TrimPrefix(n, "github/"), &a) == nil && a.ClientID != "" {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// KnownFor returns the known app owned by owner (any case), newest first.
func (s *Store) KnownFor(owner string) *App {
	for _, a := range s.Known() {
		if strings.EqualFold(a.Owner, owner) {
			return &a
		}
	}
	return nil
}

// KnownByID returns the known app with this id.
func (s *Store) KnownByID(id int64) *App {
	for _, a := range s.Known() {
		if a.ID == id {
			return &a
		}
	}
	return nil
}

// Forget drops a known app (for example one deleted on GitHub).
func (s *Store) Forget(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remove(fmt.Sprintf("apps/%d", id))
}

// Disconnect forgets the connected app. It stays among the known apps (and
// on GitHub), so connecting the same account again reuses it.
func (s *Store) Disconnect() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var a App
	if s.read("app", &a) == nil && a.ClientID != "" {
		// Apps connected before known apps were kept.
		if err := s.remember(&a); err != nil {
			return err
		}
	}
	for _, f := range []string{"app", "user"} {
		if err := s.remove(f); err != nil {
			return err
		}
	}
	return nil
}

// Login is the CLI's sign-in.
type Login struct {
	User  User  `json:"user"`
	Token Token `json:"token"`
}

// Login returns the CLI's sign-in, or nil.
func (s *Store) Login() *Login {
	s.mu.Lock()
	defer s.mu.Unlock()
	var l Login
	if s.read("user", &l) != nil || l.Token.Access == "" {
		return nil
	}
	return &l
}

// SaveLogin records the CLI's sign-in.
func (s *Store) SaveLogin(l *Login) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("user", l)
}

// Logout forgets the CLI's sign-in.
func (s *Store) Logout() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remove("user")
}

// UserToken returns a usable token for the CLI's sign-in, refreshing it if
// needed.
func (s *Store) UserToken(ctx context.Context) (string, *User, error) {
	a, l := s.App(), s.Login()
	if a == nil {
		return "", nil, errors.New("GitHub is not connected: run `connect github` (or use Connect GitHub in the console)")
	}
	if l == nil {
		return "", nil, errors.New("not signed in to GitHub: run `login github`")
	}
	if l.Token.Expired() {
		t, err := NewClient(a.Hosts()).Refresh(ctx, a, &l.Token)
		if err != nil {
			return "", nil, err
		}
		l.Token = *t
		if err := s.SaveLogin(l); err != nil {
			return "", nil, err
		}
	}
	return l.Token.Access, &l.User, nil
}

// NewState returns a random value for the state of a sign-in or connect.
func NewState() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// NormalizeRepo turns a repository name as recorded in an index (a git URL
// or owner/name) into owner/name for GitHub, or "" when it is not on host.
func NormalizeRepo(repo, webHost string) string {
	r := strings.TrimSuffix(strings.TrimSpace(repo), ".git")
	host := strings.TrimPrefix(strings.TrimPrefix(webHost, "https://"), "http://")
	for _, p := range []string{"https://" + host + "/", "http://" + host + "/", "git@" + host + ":", "ssh://git@" + host + "/"} {
		if strings.HasPrefix(r, p) {
			r = strings.TrimPrefix(r, p)
			break
		}
	}
	if strings.Contains(r, "://") || strings.Contains(r, "@") {
		return ""
	}
	parts := strings.Split(strings.Trim(r, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
}

// --- REST and GraphQL calls on someone's behalf ---

// API calls the REST API at path (starting with /) with token. in is sent
// as JSON; out receives the JSON reply. A GitHub error is an *Error.
func (c *Client) API(ctx context.Context, method, path, token string, in, out any) error {
	auth := ""
	if token != "" {
		auth = "Bearer " + token
	}
	return c.send(ctx, method, c.Hosts.API+path, auth, nil, in, out)
}

// GraphQLURL is where the GraphQL API is: api.github.com/graphql, or
// /api/graphql on GitHub Enterprise Server.
func (h Hosts) GraphQLURL() string {
	if strings.HasSuffix(h.API, "/api/v3") {
		return strings.TrimSuffix(h.API, "/v3") + "/graphql"
	}
	return h.API + "/graphql"
}

// GraphQL runs one query or mutation. GitHub reports most GraphQL failures
// in the reply's errors list with status 200; those come back as an error.
func (c *Client) GraphQL(ctx context.Context, token, query string, vars map[string]any, out any) error {
	var r struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.send(ctx, "POST", c.Hosts.GraphQLURL(), "Bearer "+token, nil, map[string]any{"query": query, "variables": vars}, &r); err != nil {
		return err
	}
	if len(r.Errors) > 0 {
		var msgs []string
		for _, e := range r.Errors {
			msgs = append(msgs, e.Message)
		}
		return errors.New(strings.Join(msgs, "; "))
	}
	if out != nil && len(r.Data) > 0 {
		return json.Unmarshal(r.Data, out)
	}
	return nil
}

// IsStatus reports whether err is a GitHub reply with that status.
func IsStatus(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

// Message is the "message" of GitHub's error body, or "" when the body is
// not GitHub's JSON error.
func (e *Error) Message() string {
	var b struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(e.Body), &b) != nil {
		return ""
	}
	return b.Message
}

// RefExistsMessage is what GitHub says when POST /git/refs names a ref
// that is already there.
const RefExistsMessage = "Reference already exists"

// IsRefExists reports whether err is GitHub refusing to create a ref
// because it already exists: a 422 whose message says so. GitHub answers
// 422 for other reasons too ("Validation failed, or the endpoint has been
// spammed": a bad sha or name, or too many refs created), and those are
// not this.
func IsRefExists(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusUnprocessableEntity && strings.Contains(e.Message(), RefExistsMessage)
}
