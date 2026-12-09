// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package forge connects GitLab and Bitbucket the way the console connects
// GitHub: the customer registers an OAuth application on their own GitLab
// (gitlab.com or self-managed) or Bitbucket Cloud workspace, pastes its id
// and secret into the engine once, and then people sign in with their own
// account. Their sign-in decides which repositories they can scan and
// where Accept may open a merge request (GitLab) or pull request
// (Bitbucket), always as them.
//
// The application's secret stays in the engine's data folder (readable by
// the engine's user only) and is never shown again. Tomosu holds no
// application or key that can reach customer repositories.
package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
	"github.com/tomosuai/tomosu/engine/state"
)

// Hosts this package connects.
const (
	GitLab    = "gitlab"
	Bitbucket = "bitbucket"
)

// Hosts lists them in the order the console shows them.
var Hosts = []string{GitLab, Bitbucket}

// Title is the host's name as people write it.
func Title(host string) string {
	switch host {
	case GitLab:
		return "GitLab"
	case Bitbucket:
		return "Bitbucket"
	}
	return host
}

// Request words: "merge request" on GitLab, "pull request" elsewhere.
func RequestWord(host string) string {
	if host == GitLab {
		return "merge request"
	}
	return "pull request"
}

// App is one connected OAuth application.
type App struct {
	Host string `json:"host"`
	// Web is where people sign in (https://gitlab.com, a self-managed
	// GitLab, or https://bitbucket.org).
	Web string `json:"web"`
	// API overrides the API address (tests, unusual setups). Empty means
	// Web + "/api/v4" on GitLab and https://api.bitbucket.org/2.0 on
	// Bitbucket.
	API       string    `json:"api,omitempty"`
	ClientID  string    `json:"client_id"`
	Secret    string    `json:"secret"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// DefaultWeb is the public service for a host.
func DefaultWeb(host string) string {
	if host == Bitbucket {
		return "https://bitbucket.org"
	}
	return "https://gitlab.com"
}

// APIBase is where the host's API is.
func (a *App) APIBase() string {
	if a.API != "" {
		return strings.TrimRight(a.API, "/")
	}
	if a.Host == Bitbucket {
		if strings.TrimRight(a.Web, "/") == "https://bitbucket.org" {
			return "https://api.bitbucket.org/2.0"
		}
		return strings.TrimRight(a.Web, "/") + "/2.0"
	}
	return strings.TrimRight(a.Web, "/") + "/api/v4"
}

// Scopes the application must be given, as the host names them.
func Scopes(host string) []string {
	if host == Bitbucket {
		return []string{"Account: Read", "Repositories: Write", "Pull requests: Write"}
	}
	return []string{"api", "read_user"}
}

// NewAppURL is the host's page for registering a new OAuth application.
func NewAppURL(host, web, workspace string) string {
	web = strings.TrimRight(firstOr(web, DefaultWeb(host)), "/")
	if host == Bitbucket {
		if workspace != "" {
			return web + "/" + url.PathEscape(workspace) + "/workspace/settings/oauth-consumers/new"
		}
		return web + "/account/workspaces/"
	}
	return web + "/-/user_settings/applications"
}

// --- the store ---

// Store keeps the connected applications in the engine's state database
// (private to the engine's user, see package state). Files an older version
// kept in <data dir>/forges/<host>.json are imported once.
type Store struct {
	db  *state.DB
	err error
	mu  sync.Mutex
}

// OpenStore opens the store under dataDir.
func OpenStore(dataDir string) *Store {
	s := &Store{}
	s.db, s.err = state.Open(dataDir)
	if s.err == nil {
		for _, h := range []string{GitLab, Bitbucket} {
			_ = s.db.ImportDoc("forges/"+h, filepath.Join(dataDir, "forges", h+".json"))
		}
	}
	return s
}

// App returns the connected application for a host, or nil.
func (s *Store) App(host string) *App {
	if s == nil || s.err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok, err := s.db.GetDoc("forges/" + host)
	if err != nil || !ok {
		return nil
	}
	var a App
	if json.Unmarshal(b, &a) != nil || a.ClientID == "" {
		return nil
	}
	a.Host = host
	return &a
}

// Save connects an application, replacing any earlier one for the host.
func (s *Store) Save(a App) error {
	if a.Host != GitLab && a.Host != Bitbucket {
		return fmt.Errorf("unknown host %q", a.Host)
	}
	a.ClientID, a.Secret = strings.TrimSpace(a.ClientID), strings.TrimSpace(a.Secret)
	if a.ClientID == "" || a.Secret == "" {
		return errors.New("paste both the application id and its secret")
	}
	a.Web = strings.TrimRight(strings.TrimSpace(firstOr(a.Web, DefaultWeb(a.Host))), "/")
	if u, err := url.Parse(a.Web); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("%q is not a web address (for example %s)", a.Web, DefaultWeb(a.Host))
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	if s.err != nil {
		return s.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.PutDoc("forges/"+a.Host, b)
}

// Delete disconnects a host.
func (s *Store) Delete(host string) error {
	if s.err != nil {
		return s.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.DeleteDoc("forges/" + host)
}

// --- sign-in ---

// Token is a person's sign-in.
type Token struct {
	Access  string    `json:"access"`
	Refresh string    `json:"refresh,omitempty"`
	Expiry  time.Time `json:"expiry,omitempty"`
}

// Expired reports whether the token needs refreshing (with a minute's
// margin).
func (t Token) Expired() bool {
	return !t.Expiry.IsZero() && time.Now().Add(time.Minute).After(t.Expiry)
}

// User is who signed in.
type User struct {
	Login string `json:"login"`
	Name  string `json:"name,omitempty"`
	// ID is the person's id on the host: a number on GitLab, a uuid on Bitbucket.
	ID string `json:"id,omitempty"`
}

// Repo is a repository the person can reach.
type Repo struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch,omitempty"`
	Private       bool   `json:"private"`
	Push          bool   `json:"push"`
	Admin         bool   `json:"admin"`
}

// Client talks to one host for one connected application.
type Client struct {
	App  *App
	HTTP *http.Client
}

// New returns a client for a.
func New(a *App) *Client {
	return &Client{App: a, HTTP: safehttp.Guard(&http.Client{Timeout: 60 * time.Second})}
}

// AuthorizeURL is where the person is sent to sign in.
func (c *Client) AuthorizeURL(redirect, state string) string {
	web := strings.TrimRight(c.App.Web, "/")
	q := url.Values{"client_id": {c.App.ClientID}, "response_type": {"code"}, "state": {state}}
	if c.App.Host == Bitbucket {
		// Bitbucket sends people back to the consumer's callback address.
		return web + "/site/oauth2/authorize?" + q.Encode()
	}
	q.Set("redirect_uri", redirect)
	q.Set("scope", "api read_user")
	return web + "/oauth/authorize?" + q.Encode()
}

// tokenURL is where codes and refresh tokens are exchanged.
func (c *Client) tokenURL() string {
	if c.App.Host == Bitbucket {
		return strings.TrimRight(c.App.Web, "/") + "/site/oauth2/access_token"
	}
	return strings.TrimRight(c.App.Web, "/") + "/oauth/token"
}

func (c *Client) token(ctx context.Context, form url.Values) (*Token, error) {
	if c.App.Host == GitLab {
		form.Set("client_id", c.App.ClientID)
		form.Set("client_secret", c.App.Secret)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.tokenURL(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.App.Host == Bitbucket {
		req.SetBasicAuth(c.App.ClientID, c.App.Secret)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var out struct {
		Access    string `json:"access_token"`
		Refresh   string `json:"refresh_token"`
		ExpiresIn int64  `json:"expires_in"`
		Error     string `json:"error"`
		Desc      string `json:"error_description"`
	}
	_ = json.Unmarshal(b, &out)
	if res.StatusCode/100 != 2 || out.Access == "" {
		msg := firstOr(out.Desc, out.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(b))
		}
		return nil, fmt.Errorf("%s refused the sign-in (%d): %s", Title(c.App.Host), res.StatusCode, clip(msg, 200))
	}
	t := &Token{Access: out.Access, Refresh: out.Refresh}
	if out.ExpiresIn > 0 {
		t.Expiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	return t, nil
}

// Exchange turns the code the host sent back into a token.
func (c *Client) Exchange(ctx context.Context, code, redirect string) (*Token, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}}
	if c.App.Host == GitLab {
		form.Set("redirect_uri", redirect)
	}
	return c.token(ctx, form)
}

// Refresh renews an expired token.
func (c *Client) Refresh(ctx context.Context, t Token, redirect string) (*Token, error) {
	if t.Refresh == "" {
		return nil, errors.New("the sign-in has expired; sign in again")
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}}
	if c.App.Host == GitLab {
		form.Set("redirect_uri", redirect)
	}
	return c.token(ctx, form)
}

// Error is an unexpected answer from the host.
type Error struct {
	Status int
	Body   string
}

func (e *Error) Error() string {
	return fmt.Sprintf("the host answered %d: %s", e.Status, clip(strings.TrimSpace(e.Body), 300))
}

// IsStatus reports whether err is an answer with this status.
func IsStatus(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

// call makes one API request; in is JSON unless it is a *multipart body.
func (c *Client) call(ctx context.Context, tok, method, path string, in, out any) error {
	var body io.Reader
	ctype := ""
	switch v := in.(type) {
	case nil:
	case *multipartBody:
		body, ctype = v.buf, v.ctype
	default:
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ctype = bytes.NewReader(b), "application/json"
	}
	u := path
	if !strings.HasPrefix(path, "http") {
		u = c.App.APIBase() + path
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("Accept", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if res.StatusCode/100 != 2 {
		return &Error{Status: res.StatusCode, Body: string(b)}
	}
	if out == nil || len(b) == 0 {
		return nil
	}
	if p, ok := out.(*[]byte); ok {
		*p = b
		return nil
	}
	return json.Unmarshal(b, out)
}

type multipartBody struct {
	buf   *bytes.Buffer
	ctype string
}

// project is a GitLab project path for the API.
func project(repo string) string { return "/projects/" + url.PathEscape(repo) }

// Me is who signed in.
func (c *Client) Me(ctx context.Context, tok string) (*User, error) {
	if c.App.Host == Bitbucket {
		var u struct {
			Username    string `json:"username"`
			Nickname    string `json:"nickname"`
			DisplayName string `json:"display_name"`
			UUID        string `json:"uuid"`
		}
		if err := c.call(ctx, tok, "GET", "/user", nil, &u); err != nil {
			return nil, err
		}
		return &User{Login: firstOr(u.Username, u.Nickname), Name: u.DisplayName, ID: u.UUID}, nil
	}
	var u struct {
		Username string `json:"username"`
		Name     string `json:"name"`
		ID       int64  `json:"id"`
	}
	if err := c.call(ctx, tok, "GET", "/user", nil, &u); err != nil {
		return nil, err
	}
	id := ""
	if u.ID > 0 {
		id = strconv.FormatInt(u.ID, 10)
	}
	return &User{Login: u.Username, Name: u.Name, ID: id}, nil
}

// maxPages caps how many pages of repositories are read.
const maxPages = 20

// Repos lists the repositories the person can reach, with whether they can
// push to them and administer them.
func (c *Client) Repos(ctx context.Context, tok string) ([]Repo, error) {
	var out []Repo
	if c.App.Host == Bitbucket {
		// Bitbucket retired /user/permissions/repositories (it answers 404), so ask for the workspaces the
		// person belongs to, then for their own permission on the repositories of each.
		var slugs []string
		next := "/user/workspaces?pagelen=100"
		for page := 0; next != "" && page < maxPages; page++ {
			var res struct {
				Values []struct {
					Workspace struct {
						Slug string `json:"slug"`
					} `json:"workspace"`
				} `json:"values"`
				Next string `json:"next"`
			}
			if err := c.call(ctx, tok, "GET", next, nil, &res); err != nil {
				return nil, err
			}
			for _, v := range res.Values {
				if v.Workspace.Slug != "" {
					slugs = append(slugs, v.Workspace.Slug)
				}
			}
			next = res.Next
		}
		for _, slug := range slugs {
			next := "/user/workspaces/" + url.PathEscape(slug) + "/permissions/repositories?pagelen=100"
			for page := 0; next != "" && page < maxPages; page++ {
				var res struct {
					Values []struct {
						Permission string `json:"permission"`
						Repository struct {
							FullName string `json:"full_name"`
						} `json:"repository"`
					} `json:"values"`
					Next string `json:"next"`
				}
				if err := c.call(ctx, tok, "GET", next, nil, &res); err != nil {
					return nil, err
				}
				for _, v := range res.Values {
					p := v.Permission
					if v.Repository.FullName == "" || p == "none" {
						continue
					}
					out = append(out, Repo{FullName: v.Repository.FullName, Private: true, Push: p == "write" || p == "admin", Admin: p == "admin"})
				}
				next = res.Next
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].FullName < out[j].FullName })
		return out, nil
	}
	for page := 1; page <= maxPages; page++ {
		var res []struct {
			Path          string `json:"path_with_namespace"`
			DefaultBranch string `json:"default_branch"`
			Visibility    string `json:"visibility"`
			Permissions   struct {
				Project *struct {
					Level int `json:"access_level"`
				} `json:"project_access"`
				Group *struct {
					Level int `json:"access_level"`
				} `json:"group_access"`
			} `json:"permissions"`
		}
		q := url.Values{"membership": {"true"}, "simple": {"false"}, "per_page": {"100"}, "page": {strconv.Itoa(page)}, "archived": {"false"}}
		if err := c.call(ctx, tok, "GET", "/projects?"+q.Encode(), nil, &res); err != nil {
			return nil, err
		}
		for _, p := range res {
			lvl := 0
			if p.Permissions.Project != nil {
				lvl = p.Permissions.Project.Level
			}
			if p.Permissions.Group != nil && p.Permissions.Group.Level > lvl {
				lvl = p.Permissions.Group.Level
			}
			// GitLab levels: 30 developer (push), 40 maintainer, 50 owner.
			out = append(out, Repo{FullName: p.Path, DefaultBranch: p.DefaultBranch, Private: p.Visibility != "public", Push: lvl >= 30, Admin: lvl >= 40})
		}
		if len(res) < 100 {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FullName < out[j].FullName })
	return out, nil
}

// Branch is a branch and its head commit.
type Branch = ghscan.Branch

// Branches lists a repository's branches and its default branch.
func (c *Client) Branches(ctx context.Context, tok, repo string) ([]Branch, string, error) {
	var out []Branch
	def := ""
	if c.App.Host == Bitbucket {
		var info struct {
			Main struct {
				Name string `json:"name"`
			} `json:"mainbranch"`
		}
		if err := c.call(ctx, tok, "GET", "/repositories/"+repo, nil, &info); err != nil {
			return nil, "", err
		}
		def = info.Main.Name
		next := "/repositories/" + repo + "/refs/branches?pagelen=100"
		for page := 0; next != "" && page < maxPages; page++ {
			var res struct {
				Values []struct {
					Name   string `json:"name"`
					Target struct {
						Hash string `json:"hash"`
					} `json:"target"`
				} `json:"values"`
				Next string `json:"next"`
			}
			if err := c.call(ctx, tok, "GET", next, nil, &res); err != nil {
				return nil, "", err
			}
			for _, v := range res.Values {
				out = append(out, Branch{Name: v.Name, SHA: v.Target.Hash})
			}
			next = res.Next
		}
	} else {
		var info struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := c.call(ctx, tok, "GET", project(repo), nil, &info); err != nil {
			return nil, "", err
		}
		def = info.DefaultBranch
		for page := 1; page <= maxPages; page++ {
			var res []struct {
				Name   string `json:"name"`
				Commit struct {
					ID string `json:"id"`
				} `json:"commit"`
			}
			q := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
			if err := c.call(ctx, tok, "GET", project(repo)+"/repository/branches?"+q.Encode(), nil, &res); err != nil {
				return nil, "", err
			}
			for _, v := range res {
				out = append(out, Branch{Name: v.Name, SHA: v.Commit.ID})
			}
			if len(res) < 100 {
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Name == def) != (out[j].Name == def) {
			return out[i].Name == def
		}
		return out[i].Name < out[j].Name
	})
	return out, def, nil
}

// Head is the commit a branch points at.
func (c *Client) Head(ctx context.Context, tok, repo, branch string) (string, error) {
	if c.App.Host == Bitbucket {
		var b struct {
			Target struct {
				Hash string `json:"hash"`
			} `json:"target"`
		}
		err := c.call(ctx, tok, "GET", "/repositories/"+repo+"/refs/branches/"+url.PathEscape(branch), nil, &b)
		return b.Target.Hash, err
	}
	var b struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	err := c.call(ctx, tok, "GET", project(repo)+"/repository/branches/"+url.PathEscape(branch), nil, &b)
	return b.Commit.ID, err
}

// archiveURL is where the repository at ref can be downloaded.
func (c *Client) archiveURL(repo, ref string) string {
	if c.App.Host == Bitbucket {
		return strings.TrimRight(c.App.Web, "/") + "/" + repo + "/get/" + url.PathEscape(ref) + ".tar.gz"
	}
	return c.App.APIBase() + project(repo) + "/repository/archive.tar.gz?sha=" + url.QueryEscape(ref)
}

// Download extracts the repository at ref into dir, with the same limits
// as GitHub branch scans.
func (c *Client) Download(ctx context.Context, tok, repo, ref, dir string, progress func(float64)) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.archiveURL(repo, ref), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := safehttp.Guard(&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return &Error{Status: res.StatusCode, Body: string(b)}
	}
	return ghscan.Extract(res.Body, res.ContentLength, repo, ref, dir, progress)
}

// Source is a repository source for branch scans, bound to one sign-in.
func (c *Client) Source(tok string) ghscan.Source { return source{c: c, tok: tok} }

type source struct {
	c   *Client
	tok string
}

func (s source) Head(ctx context.Context, repo, branch string) (string, error) {
	return s.c.Head(ctx, s.tok, repo, branch)
}

func (s source) Download(ctx context.Context, repo, ref, dir string, progress func(float64)) error {
	return s.c.Download(ctx, s.tok, repo, ref, dir, progress)
}

// --- fix merge requests and pull requests ---

// Bound is the client acting as one person, for opening fix requests.
type Bound struct {
	C   *Client
	Tok string
}

// Name is the host.
func (b Bound) Name() string { return b.C.App.Host }

// Info is what the fix flow needs to know about a repository.
type Info = fixpr.ForgeInfo

var _ fixpr.Forge = Bound{}

// RepoInfo looks a repository up as the person.
func (b Bound) RepoInfo(ctx context.Context, repo string) (Info, error) {
	if b.C.App.Host == Bitbucket {
		var r struct {
			IsPrivate bool `json:"is_private"`
			Main      struct {
				Name string `json:"name"`
			} `json:"mainbranch"`
		}
		if err := b.C.call(ctx, b.Tok, "GET", "/repositories/"+repo, nil, &r); err != nil {
			return Info{}, err
		}
		var perm struct {
			Values []struct {
				Permission string `json:"permission"`
			} `json:"values"`
		}
		q := url.Values{"q": {`repository.full_name="` + repo + `"`}}
		push := false
		// The workspace is the part of "workspace/repo" before the slash (the old
		// /user/permissions/repositories route is gone from Bitbucket).
		ws, _, _ := strings.Cut(repo, "/")
		if b.C.call(ctx, b.Tok, "GET", "/user/workspaces/"+url.PathEscape(ws)+"/permissions/repositories?"+q.Encode(), nil, &perm) == nil {
			for _, v := range perm.Values {
				push = push || v.Permission == "write" || v.Permission == "admin"
			}
		}
		return Info{DefaultBranch: r.Main.Name, Private: r.IsPrivate, Push: push}, nil
	}
	var p struct {
		DefaultBranch string `json:"default_branch"`
		Visibility    string `json:"visibility"`
		Permissions   struct {
			Project *struct {
				Level int `json:"access_level"`
			} `json:"project_access"`
			Group *struct {
				Level int `json:"access_level"`
			} `json:"group_access"`
		} `json:"permissions"`
	}
	if err := b.C.call(ctx, b.Tok, "GET", project(repo), nil, &p); err != nil {
		return Info{}, err
	}
	lvl := 0
	if p.Permissions.Project != nil {
		lvl = p.Permissions.Project.Level
	}
	if p.Permissions.Group != nil && p.Permissions.Group.Level > lvl {
		lvl = p.Permissions.Group.Level
	}
	return Info{DefaultBranch: p.DefaultBranch, Private: p.Visibility != "public", Push: lvl >= 30}, nil
}

// File is a file's content at ref.
func (b Bound) File(ctx context.Context, repo, ref, path string) ([]byte, error) {
	var out []byte
	var err error
	if b.C.App.Host == Bitbucket {
		err = b.C.call(ctx, b.Tok, "GET", "/repositories/"+repo+"/src/"+url.PathEscape(ref)+"/"+escapePath(path), nil, &out)
	} else {
		err = b.C.call(ctx, b.Tok, "GET", project(repo)+"/repository/files/"+url.PathEscape(path)+"/raw?ref="+url.QueryEscape(ref), nil, &out)
	}
	return out, err
}

// Head is a branch's head commit.
func (b Bound) Head(ctx context.Context, repo, branch string) (string, error) {
	return b.C.Head(ctx, b.Tok, repo, branch)
}

// Commit writes files to branch. With from set, the branch is created
// from that branch first (replacing a leftover branch of the same name);
// with from empty, the commit goes on top of the existing branch.
func (b Bound) Commit(ctx context.Context, repo, branch, from, message string, files map[string][]byte) error {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if b.C.App.Host == Bitbucket {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("message", message)
		_ = mw.WriteField("branch", branch)
		if from != "" {
			head, err := b.C.Head(ctx, b.Tok, repo, from)
			if err != nil {
				return err
			}
			_ = mw.WriteField("parents", head)
		}
		for _, p := range paths {
			fw, err := mw.CreateFormFile(p, filepath.Base(p))
			if err != nil {
				return err
			}
			if _, err := fw.Write(files[p]); err != nil {
				return err
			}
		}
		if err := mw.Close(); err != nil {
			return err
		}
		return b.C.call(ctx, b.Tok, "POST", "/repositories/"+repo+"/src", &multipartBody{buf: &buf, ctype: mw.FormDataContentType()}, nil)
	}
	if from != "" {
		// A leftover branch from an earlier, closed attempt is only ever
		// this engine's own: start it again.
		_ = b.C.call(ctx, b.Tok, "DELETE", project(repo)+"/repository/branches/"+url.PathEscape(branch), nil, nil)
	}
	actions := make([]map[string]string, 0, len(paths))
	for _, p := range paths {
		actions = append(actions, map[string]string{"action": "update", "file_path": p, "content": string(files[p])})
	}
	in := map[string]any{"branch": branch, "commit_message": message, "actions": actions}
	if from != "" {
		in["start_branch"] = from
	}
	return b.C.call(ctx, b.Tok, "POST", project(repo)+"/repository/commits", in, nil)
}

// OpenRequest opens a merge request (GitLab) or pull request (Bitbucket).
func (b Bound) OpenRequest(ctx context.Context, repo, branch, base, title, body string) (string, int, error) {
	if b.C.App.Host == Bitbucket {
		var p struct {
			ID    int `json:"id"`
			Links struct {
				HTML struct {
					Href string `json:"href"`
				} `json:"html"`
			} `json:"links"`
		}
		err := b.C.call(ctx, b.Tok, "POST", "/repositories/"+repo+"/pullrequests", map[string]any{
			"title": title, "description": body, "close_source_branch": true,
			"source":      map[string]any{"branch": map[string]string{"name": branch}},
			"destination": map[string]any{"branch": map[string]string{"name": base}},
		}, &p)
		return p.Links.HTML.Href, p.ID, err
	}
	var m struct {
		IID    int    `json:"iid"`
		WebURL string `json:"web_url"`
	}
	err := b.C.call(ctx, b.Tok, "POST", project(repo)+"/merge_requests", map[string]any{
		"source_branch": branch, "target_branch": base, "title": title, "description": body, "remove_source_branch": true,
	}, &m)
	return m.WebURL, m.IID, err
}

// RequestState is "open", "merged" or "closed".
func (b Bound) RequestState(ctx context.Context, repo string, number int) (string, error) {
	if b.C.App.Host == Bitbucket {
		var p struct {
			State string `json:"state"`
		}
		if err := b.C.call(ctx, b.Tok, "GET", fmt.Sprintf("/repositories/%s/pullrequests/%d", repo, number), nil, &p); err != nil {
			return "", err
		}
		switch p.State {
		case "MERGED":
			return "merged", nil
		case "DECLINED", "SUPERSEDED":
			return "closed", nil
		}
		return "open", nil
	}
	var m struct {
		State string `json:"state"`
	}
	if err := b.C.call(ctx, b.Tok, "GET", fmt.Sprintf("%s/merge_requests/%d", project(repo), number), nil, &m); err != nil {
		return "", err
	}
	switch m.State {
	case "merged":
		return "merged", nil
	case "closed", "locked":
		return "closed", nil
	}
	return "open", nil
}

// AutoMerge asks the host to merge once the repository's pipeline passes.
// It returns "" when that is on, otherwise why not, in words.
func (b Bound) AutoMerge(ctx context.Context, repo string, number int) string {
	if b.C.App.Host == Bitbucket {
		return "Bitbucket has no automatic merge for this, so the pull request stays open for review"
	}
	// GitLab may need a moment before the merge request accepts this.
	var err error
	for i := 0; i < 3; i++ {
		err = b.C.call(ctx, b.Tok, "PUT", fmt.Sprintf("%s/merge_requests/%d/merge", project(repo), number), map[string]any{"merge_when_pipeline_succeeds": true, "should_remove_source_branch": true}, nil)
		if err == nil {
			return ""
		}
		select {
		case <-ctx.Done():
			i = 3
		case <-time.After(time.Duration(i+1) * 700 * time.Millisecond):
		}
	}
	if IsStatus(err, 405) || IsStatus(err, 406) || IsStatus(err, 422) {
		return "GitLab could not set merge when the pipeline succeeds (no pipeline yet, or approvals are needed), so the merge request stays open for review"
	}
	return "automatic merge was not set: " + err.Error()
}

// AddToDescription appends a line to an open request's description (best
// effort).
func (b Bound) AddToDescription(ctx context.Context, repo string, number int, line string) {
	if b.C.App.Host == Bitbucket {
		var p struct {
			Description string `json:"description"`
			Title       string `json:"title"`
		}
		path := fmt.Sprintf("/repositories/%s/pullrequests/%d", repo, number)
		if b.C.call(ctx, b.Tok, "GET", path, nil, &p) == nil {
			_ = b.C.call(ctx, b.Tok, "PUT", path, map[string]string{"title": p.Title, "description": p.Description + line}, nil)
		}
		return
	}
	var m struct {
		Description string `json:"description"`
	}
	path := fmt.Sprintf("%s/merge_requests/%d", project(repo), number)
	if b.C.call(ctx, b.Tok, "GET", path, nil, &m) == nil {
		_ = b.C.call(ctx, b.Tok, "PUT", path, map[string]string{"description": m.Description + line}, nil)
	}
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

func firstOr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
