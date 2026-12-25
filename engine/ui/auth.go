// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Who may change things in the console.
//
// Without GitHub connected, a change needs the engine's start-up key (the
// UI token), as before. Once GitHub is connected (the customer's own GitHub
// App, see engine/ghapp), people sign in with GitHub instead:
//
//   - accepting or rejecting a finding needs write access to its repository;
//   - rules, contributions and the like need write access to any connected
//     repository;
//   - settings, connecting and rule bundles need an admin: a login on the
//     admin list (run.admins), or an admin of a connected repository, or,
//     when the list is empty, anyone with write access.
//
// The start-up key keeps working as a machine key (Authorization: Bearer),
// for CI, scripts and installs that never connect GitHub. Browser sessions
// are cookies (HttpOnly, SameSite=Lax) with a separate anti-forgery value
// every change must carry.

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/accesskeys"
	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/state"
)

// GitHub wires sign-in with the customer's own GitHub App.
type GitHub struct {
	Store *ghapp.Store
	// Hosts returns where GitHub is (github.com or an Enterprise Server).
	Hosts func() ghapp.Hosts
	// Admins returns the GitHub logins allowed to change settings.
	Admins func() []string
	// OnEvent records a sign-in, connect or disconnect in the operations log.
	OnEvent func(kind, actor, detail string)
	// OnSignIn is told who signed in with GitHub (login, user id, name), for
	// the learning signals' identity section (cloud.channels.identity).
	OnSignIn func(ghapp.User)
}

const (
	sessionCookie = "eng_session"
	csrfCookie    = "eng_csrf"
	stateCookie   = "eng_state"
	// installCookie marks a browser that went to GitHub's install page from
	// this console, so the sign-in GitHub sends back with the installation
	// (which carries no state) is accepted only here.
	installCookie = "eng_install"
)

// session is one signed-in or unlocked browser.
type session struct {
	id, csrf string
	// key marks a browser unlocked with the start-up key (or a one-time
	// unlock link) rather than signed in with GitHub.
	key bool
	// keyName says which key unlocked it: "start-up key", "first-time
	// setup" or "key: <name>".
	keyName string
	// accessKey is the id of the access key that unlocked it; revoking the
	// key locks the browser again.
	accessKey string
	// keyFP identifies the start-up key a key session was unlocked with.
	keyFP string
	// appID is the GitHub App a GitHub session was signed in with.
	appID int64
	// resume, on a key session started by disconnecting or switching
	// GitHub, is the GitHub session it replaced: connecting the same app
	// again signs the browser back in with it, without a trip to GitHub.
	resume string
	// person is the name typed on the Settings page by whoever uses a
	// key-unlocked browser. It is recorded next to the key ("Ana (start-up
	// key)"), never instead of it, and kept for the browser's session.
	person string
	// host is "gitlab" or "bitbucket" for a session signed in there; ""
	// for GitHub and key sessions. ftok is that sign-in's token.
	host    string
	ftok    forge.Token
	prsAt   time.Time
	user    ghapp.User
	token   ghapp.Token
	repos   map[string]ghapp.Repo
	started time.Time
	expires time.Time
	// mu guards repos, reposAt, person, token and expires, which change
	// while the person uses the console.
	mu      sync.Mutex
	reposAt time.Time
}

// repoMap returns the repositories this person can reach through the app.
func (se *session) repoMap() map[string]ghapp.Repo {
	se.mu.Lock()
	defer se.mu.Unlock()
	return se.repos
}

type sessions struct {
	mu sync.Mutex
	m  map[string]*session
	// db keeps the sessions across restarts (nil keeps them in memory).
	db *state.DB
}

// get returns a live session, extending it when it is used.
func (ss *sessions) get(id string) *session {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	s := ss.m[id]
	if s == nil {
		return nil
	}
	now := time.Now()
	s.mu.Lock()
	expired := now.After(s.expires)
	extend := !expired && s.expires.Sub(now) < sessionTTL-24*time.Hour
	if extend {
		s.expires = now.Add(sessionTTL)
		if !s.started.IsZero() && s.expires.After(s.started.Add(sessionMaxAge)) {
			s.expires = s.started.Add(sessionMaxAge)
		}
	}
	s.mu.Unlock()
	if expired {
		delete(ss.m, id)
		ss.saveLocked()
		return nil
	}
	if extend {
		ss.saveLocked()
	}
	return s
}

func (ss *sessions) put(s *session) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	now := time.Now()
	if s.started.IsZero() {
		s.started = now
	}
	if s.expires.IsZero() {
		s.expires = now.Add(sessionTTL)
	}
	for id, o := range ss.m {
		if now.After(o.expires) {
			delete(ss.m, id)
		}
	}
	ss.m[s.id] = s
	ss.saveLocked()
}

func (ss *sessions) drop(id string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	delete(ss.m, id)
	ss.saveLocked()
}

// dropHost signs out everyone signed in with a host (it was disconnected).
func (ss *sessions) dropHost(host string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for id, se := range ss.m {
		if se.host == host {
			delete(ss.m, id)
		}
	}
	ss.saveLocked()
}

// setCookies gives the browser its session.
func setSessionCookies(w http.ResponseWriter, r *http.Request, se *session) {
	sec := secureCookie(r)
	age := int(sessionMaxAge.Seconds())
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: se.id, Path: "/", MaxAge: age, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: sec})
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: se.csrf, Path: "/", MaxAge: age, SameSite: http.SameSiteStrictMode, Secure: sec})
}

// connecting holds the state of Connect flows in progress.
type connecting struct {
	mu   sync.Mutex
	m    map[string]time.Time
	org  map[string]string // the organisation asked for, by state
	back map[string]string // the page to come back to, by state
}

func (c *connecting) add(state string) { c.addFor(state, "", "") }

func (c *connecting) addFor(state, org, back string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[state] = time.Now()
	if c.org == nil {
		c.org, c.back = map[string]string{}, map[string]string{}
	}
	c.org[state], c.back[state] = org, back
}

func (c *connecting) take(state string) bool {
	ok, _, _ := c.takeOrg(state)
	return ok
}

// takeOrg uses a state once and returns the organisation that was asked for
// and the page to come back to.
func (c *connecting) takeOrg(state string) (bool, string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.m[state]
	org, back := c.org[state], c.back[state]
	delete(c.m, state)
	delete(c.org, state)
	delete(c.back, state)
	return ok && time.Since(at) < 30*time.Minute, org, back
}

func (s *server) app() *ghapp.App {
	if s.cfg.GitHub == nil || s.cfg.GitHub.Store == nil {
		return nil
	}
	return s.cfg.GitHub.Store.App()
}

func (s *server) session(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	se := s.sess.get(c.Value)
	if se == nil {
		return nil
	}
	switch {
	case se.key:
	case se.host != "":
		// A GitLab or Bitbucket session works while that host is connected.
		if s.forgeApp(se.host) == nil {
			return nil
		}
	default:
		// A GitHub session works only with the app it was signed in with.
		if a := s.app(); a == nil || a.ID != se.appID {
			return nil
		}
	}
	if se.accessKey != "" && (s.cfg.Keys == nil || !s.cfg.Keys.Has(se.accessKey)) {
		s.sess.drop(se.id)
		return nil
	}
	return se
}

// githubSession is a session signed in with GitHub (not a key unlock, nor
// GitLab or Bitbucket).
func (s *server) githubSession(r *http.Request) *session {
	if se := s.session(r); se != nil && !se.key && se.host == "" {
		return se
	}
	return nil
}

func (s *server) machineKey(r *http.Request) bool {
	_, ok := s.machineKeyName(r)
	return ok
}

// machineKeyName checks a key sent with the request (Authorization: Bearer
// or a token form field): the start-up key or an access key.
func (s *server) machineKeyName(r *http.Request) (string, bool) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" {
		tok = r.FormValue("token")
	}
	return s.keyName(tok)
}

// keyName says whose key tok is.
func (s *server) keyName(tok string) (string, bool) {
	name, _, ok := s.keyWho(tok)
	return name, ok
}

// keyWho also returns the access key's id ("" for the start-up key).
func (s *server) keyWho(tok string) (string, string, bool) {
	name, id, _, ok := s.keyFull(tok)
	return name, id, ok
}

// keyFull also returns the key's scope (review C7): the start-up key is
// admin; an access key has the scope it was made with.
func (s *server) keyFull(tok string) (name, id, scope string, ok bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", "", "", false
	}
	if s.cfg.Token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.Token)) == 1 {
		return "machine key", "", accesskeys.ScopeAdmin, true
	}
	if s.cfg.Keys != nil {
		if k, ok := s.cfg.Keys.Check(tok); ok {
			return "key: " + k.Name, k.ID, k.Scope, true
		}
	}
	return "", "", "", false
}

// machineKeyScope is machineKeyName with the key's scope.
func (s *server) machineKeyScope(r *http.Request) (string, string, bool) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" {
		tok = r.FormValue("token")
	}
	name, _, scope, ok := s.keyFull(tok)
	return name, scope, ok
}

// sessionScope is what a key-unlocked browser may do: the scope of the
// access key that unlocked it, or admin for the start-up key.
func (s *server) sessionScope(se *session) string {
	if !se.key {
		return ""
	}
	if se.accessKey == "" || s.cfg.Keys == nil {
		return accesskeys.ScopeAdmin
	}
	sc, ok := s.cfg.Keys.ScopeOf(se.accessKey)
	if !ok {
		return ""
	}
	return sc
}

// scopeNeed is the key scope a change scope needs.
func scopeNeed(scope string) string {
	if scope == scopeAdmin {
		return accesskeys.ScopeAdmin
	}
	return accesskeys.ScopeWrite
}

// sessionActor names who unlocked a key session.
func sessionActor(se *session) string {
	key := se.keyName
	if key == "" {
		key = "start-up key"
	}
	se.mu.Lock()
	person := se.person
	se.mu.Unlock()
	if person != "" {
		return person + " (" + key + ")"
	}
	return key
}

// auditIdentity says how this request's changes are recorded: a GitHub
// login is the identity and cannot be renamed; a key-unlocked browser can
// add a person's name to the key.
func (s *server) auditIdentity(r *http.Request) (recordedAs, person string, canName bool) {
	se := s.session(r)
	if se == nil {
		return "", "", true
	}
	if !se.key {
		return se.user.Login, "", false
	}
	se.mu.Lock()
	person = se.person
	se.mu.Unlock()
	return sessionActor(se), person, true
}

// rememberPerson stores the name typed for the audit log on a key-unlocked
// browser's session. It reports whether the name changed.
func (s *server) rememberPerson(r *http.Request, name string) bool {
	se := s.session(r)
	if se == nil || !se.key {
		return false
	}
	name = strings.TrimSpace(name)
	if len(name) > 80 {
		name = name[:80]
	}
	se.mu.Lock()
	changed := se.person != name
	se.person = name
	se.mu.Unlock()
	if changed {
		s.sess.save()
	}
	return changed
}

func (s *server) isAdmin(se *session) bool {
	if se.key {
		return s.sessionScope(se) == accesskeys.ScopeAdmin
	}
	// The person who owns a personal app is an admin here.
	if a := s.app(); se.host == "" && a != nil && a.PersonalOwner() && strings.EqualFold(a.Owner, se.user.Login) {
		return true
	}
	admins := []string(nil)
	if s.cfg.GitHub != nil && s.cfg.GitHub.Admins != nil {
		admins = s.cfg.GitHub.Admins()
	}
	for _, a := range admins {
		a = strings.TrimPrefix(a, "@")
		// run.admins may name a GitLab or Bitbucket login as gitlab:name.
		if h, name, ok := strings.Cut(a, ":"); ok {
			if h == se.host && strings.EqualFold(name, se.user.Login) {
				return true
			}
			continue
		}
		if se.host == "" && strings.EqualFold(a, se.user.Login) {
			return true
		}
	}
	anyPush := false
	for _, r := range se.repoMap() {
		if r.Admin {
			return true
		}
		anyPush = anyPush || r.Push
	}
	return len(admins) == 0 && anyPush
}

// canWrite says whether the signed-in person may act on a finding in repo.
//
//   - repo "" is a change that belongs to no repository (rules,
//     contributions): admins and anyone with push access somewhere.
//   - A repository on the code host the person signed in with: that host
//     decides, from the person's own repository list. They need push access
//     to it; being an admin here does not widen that, and a repository
//     missing from the list is refused (security review S2).
//   - A repository on another code host (a GitLab URL for someone signed in
//     with GitHub, say) is refused: their permissions there are unknown.
//   - A name that is on no code host (a local folder scanned from the
//     command line, or a bare repo name set in the configuration) is local
//     code: admins only.
//
// Machine keys and key-unlocked browsers may always act.
func (s *server) canWrite(se *session, repo string) bool {
	if se.key {
		return accesskeys.Allows(s.sessionScope(se), accesskeys.ScopeWrite)
	}
	if strings.TrimSpace(repo) == "" {
		if s.isAdmin(se) {
			return true
		}
		for _, r := range se.repoMap() {
			if r.Push {
				return true
			}
		}
		return false
	}
	key, local := s.repoKey(se, repo)
	switch {
	case key != "":
		r, ok := se.repoMap()[key]
		return ok && r.Push
	case local:
		return s.isAdmin(se)
	}
	return false
}

// repoKey places repo for this session. key is its entry in the session's
// repository list when repo is on the code host the person signed in with
// (permissions are kept per host, so the same name on GitHub and GitLab
// never mix). local reports a name on no code host at all. Both empty means
// a repository on some other code host.
func (s *server) repoKey(se *session, repo string) (key string, local bool) {
	r := strings.TrimSuffix(strings.TrimSpace(repo), ".git")
	web := s.hosts().Web
	if se.host != "" {
		web = ""
		if a := s.forgeApp(se.host); a != nil {
			web = a.Web
		}
		if web == "" {
			web = forge.DefaultWeb(se.host)
		}
	}
	host := strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(web, "https://"), "http://"), "/")
	for _, p := range []string{"https://" + host + "/", "http://" + host + "/", "git@" + host + ":", "ssh://git@" + host + "/"} {
		if host != "" && len(r) > len(p) && strings.EqualFold(r[:len(p)], p) {
			r = r[len(p):]
			break
		}
	}
	if strings.Contains(r, "://") || strings.Contains(r, "@") {
		return "", false // a URL on another host
	}
	parts := strings.Split(strings.Trim(r, "/"), "/")
	if len(parts) < 2 {
		return "", true // a bare name: local code
	}
	if strings.Contains(parts[0], ".") && len(parts) > 2 {
		return "", false // host/owner/name on another host
	}
	for _, p := range parts {
		if p == "" {
			return "", true
		}
	}
	if se.host == "" {
		// GitHub repositories are always owner/name.
		return strings.ToLower(parts[0] + "/" + parts[1]), false
	}
	return strings.ToLower(strings.Join(parts, "/")), false
}

// hostTitle names a session's code host for messages.
func hostTitle(host string) string {
	switch host {
	case "":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	case "bitbucket":
		return "Bitbucket"
	}
	return host
}

func (s *server) hosts() ghapp.Hosts {
	if a := s.app(); a != nil {
		return a.Hosts()
	}
	if s.cfg.GitHub != nil && s.cfg.GitHub.Hosts != nil {
		return s.cfg.GitHub.Hosts()
	}
	return ghapp.DefaultHosts
}

// Scopes of a change.
const (
	scopeAdmin = "admin"
	scopeWrite = "write"
)

// allow decides whether this request may make a change. repo matters for
// scopeWrite. It returns who is acting, for the audit log, or a message.
func (s *server) allow(r *http.Request, scope, repo string) (actor string, msg string, ok bool) {
	if name, ks, ok := s.machineKeyScope(r); ok {
		if !accesskeys.Allows(ks, scopeNeed(scope)) {
			return "", "this key may only " + map[string]string{accesskeys.ScopeRead: "read", accesskeys.ScopeWrite: "act on findings"}[ks] + "; this needs a key with the " + scopeNeed(scope) + " scope", false
		}
		return name, "", true
	}
	se := s.session(r)
	if se == nil {
		if s.app() != nil {
			return "", "sign in with GitHub (or unlock this browser) to make changes", false
		}
		return "", "unlock this browser first: open /unlock and enter the start-up key", false
	}
	sent := r.Header.Get("X-CSRF-Token")
	if sent == "" {
		sent = r.FormValue("csrf")
	}
	if subtle.ConstantTimeCompare([]byte(sent), []byte(se.csrf)) != 1 {
		return "", "this form is out of date; reload the page and try again", false
	}
	// Decide on a current repository list: access removed on the code host
	// stops working within a minute, and if the host cannot be asked the
	// change is refused rather than allowed on an old list.
	if err := s.refreshRepos(r.Context(), r, se, permsMaxAge); err != nil {
		return "", "your access could not be checked with " + hostTitle(se.host) + " just now, so nothing was changed; try again in a moment", false
	}
	switch {
	case se.key && !accesskeys.Allows(s.sessionScope(se), scopeNeed(scope)):
		return "", "this browser was unlocked with a key that may not do this; unlock it with a key with the " + scopeNeed(scope) + " scope", false
	case scope == scopeAdmin && !s.isAdmin(se):
		return "", se.user.Login + " is not an admin here (ask to be added to run.admins)", false
	case scope == scopeWrite && !s.canWrite(se, repo):
		return "", se.user.Login + " has no write access to " + firstOr(repo, "a connected repository"), false
	}
	if se.key {
		return sessionActor(se), "", true
	}
	return se.user.Login, "", true
}

// authorized is the admin check, for the changes that were token-only.
func (s *server) authorized(r *http.Request) bool {
	_, _, ok := s.allow(r, scopeAdmin, "")
	return ok
}

// actor names who made a change: the signed-in login, the name typed in a
// form, or the machine key.
func (s *server) actor(r *http.Request) string {
	if se := s.session(r); se != nil {
		if se.key {
			return sessionActor(se)
		}
		return se.user.Login
	}
	if a := r.FormValue("actor"); a != "" {
		return a
	}
	if name, ok := s.machineKeyName(r); ok {
		return name
	}
	return "ui"
}

func secureCookie(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func (s *server) authRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/me", s.me)
	mux.HandleFunc("GET /connect/github", s.connectPage)
	mux.HandleFunc("POST /connect/github/start", s.connectStart)
	mux.HandleFunc("GET /connect/github/created", s.connectCreated)
	mux.HandleFunc("GET /connect/github/installed", s.connectInstalled)
	mux.HandleFunc("GET /connect/github/install", s.installPage)
	mux.HandleFunc("POST /connect/github/disconnect", s.disconnect)
	mux.HandleFunc("GET /auth/github/login", s.login)
	mux.HandleFunc("GET /auth/github/callback", s.callback)
	mux.HandleFunc("POST /auth/logout", jsonAnswers(s.logout))
}

// me tells the page who is signed in, so it can show the right controls.
func (s *server) me(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"github_connected": s.app() != nil, "signed_in": false, "unlocked": false, "can_change": false, "setup_open": s.setupOpen(r),
		"restart_needed": s.restart.needed.Load(), "can_restart": false}
	// What the key in the Authorization header may do, "" when there is none
	// or it is not valid. Reads can be open on the engine's own computer, so
	// a read that works does not say a key is good; this does.
	_, _, keyScope, _ := s.keyFull(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	out["key_scope"] = keyScope
	if se := s.session(r); se != nil && s.cfg.Restart != nil && s.isAdmin(se) {
		out["can_restart"] = true
	}
	if a := s.app(); a != nil {
		out["app"] = a.Slug
		out["login_url"] = "/auth/github/login"
	}
	if se := s.session(r); se != nil {
		out["can_change"] = true
		if se.key {
			out["unlocked"], out["user"], out["admin"] = true, sessionActor(se), s.isAdmin(se)
			out["can_change"] = s.canWrite(se, "")
		} else {
			repos := make([]string, 0, len(se.repoMap()))
			for _, rp := range se.repoMap() {
				repos = append(repos, rp.FullName)
			}
			out["signed_in"], out["user"], out["admin"], out["repos"] = true, se.user.Login, s.isAdmin(se), repos
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func baseURL(r *http.Request) string {
	scheme := "http"
	if secureCookie(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *server) connectPage(w http.ResponseWriter, r *http.Request) {
	gh := s.ghStatus(r, "/connect/github")
	gh.Open = true
	data := map[string]any{"App": s.app(), "Base": baseURL(r), "Product": brand.DisplayName,
		"Problem": r.URL.Query().Get("problem"), "Done": r.URL.Query().Get("done"), "Web": s.hosts().Web, "Perms": ghapp.Permissions,
		"GH": gh}
	if se := s.githubSession(r); se != nil {
		data["User"] = se.user.Login
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = authTmpl.ExecuteTemplate(w, "connect", data)
}

// connectStart connects GitHub for an organisation or a personal account.
// It reuses an app this engine connected before whenever it can (the one
// already connected, or a known one for the same account), so connecting
// again never creates another app on GitHub. Only when there is none does
// it show the button that sends a new app's description to GitHub.
func (s *server) connectStart(w http.ResponseWriter, r *http.Request) {
	if s.cfg.GitHub == nil {
		http.Error(w, "GitHub connection is not available here", http.StatusNotFound)
		return
	}
	back := safeNext(firstOr(r.FormValue("back"), "/connect/github"))
	fail := func(msg string) {
		sep := "?"
		if strings.Contains(back, "?") {
			sep = "&"
		}
		http.Redirect(w, r, back+sep+"problem="+url.QueryEscape(msg)+"#github", http.StatusSeeOther)
	}
	actor, _, ok := s.allow(r, scopeAdmin, "")
	switch {
	case ok:
	case s.setupOpen(r) && sameSite(r) && r.FormValue("token") == "" && r.Header.Get("Authorization") == "":
		// First-time setup on the engine's own computer needs no key.
		s.startKeySession(w, r, "first-time setup", "", "for first-time setup on the engine's computer")
		actor = "first-time setup"
	case s.app() != nil && s.githubSession(r) != nil:
		fail("Only an admin can change the GitHub connection.")
		return
	default:
		http.Redirect(w, r, "/unlock?next="+url.QueryEscape(back)+"&problem="+url.QueryEscape("Unlock this browser first, then connect GitHub."), http.StatusSeeOther)
		return
	}
	base := strings.TrimRight(firstOr(r.FormValue("base"), baseURL(r)), "/")
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		fail("the console address must look like http://host:port")
		return
	}
	st := s.cfg.GitHub.Store
	var want *ghapp.App // a known app to reuse
	org, personal := "", false
	if id, err := strconv.ParseInt(r.FormValue("app"), 10, 64); err == nil && id > 0 {
		if want = st.KnownByID(id); want == nil {
			fail("That app is no longer known here; connect the account again.")
			return
		}
	} else {
		where := r.FormValue("where")
		personal = where == "personal" || (where == "" && strings.TrimSpace(r.FormValue("org")) == "")
		if !personal {
			org = ghapp.NormalizeOrg(r.FormValue("org"))
			if org == "" {
				fail("Type the organisation's name as it appears on GitHub (github.com/NAME), or choose your personal account.")
				return
			}
			if strings.ContainsAny(org, " \t") {
				fail(fmt.Sprintf("GitHub organisation names have no spaces. Use the name from its address, github.com/NAME (for example %q).", strings.Join(strings.Fields(org), "-")))
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			login, kind, err := ghapp.NewClient(s.hosts()).Account(ctx, org)
			cancel()
			switch {
			case errors.Is(err, ghapp.ErrNoAccount):
				fail(fmt.Sprintf("GitHub has no organisation called %q. Use the name from its address, github.com/NAME.", org))
				return
			case err == nil && kind == "User":
				fail(fmt.Sprintf("%q is a personal account, not an organisation. Choose \"Connect my personal account\" for it.", login))
				return
			case err == nil:
				org = login // GitHub's exact spelling
			}
			// If GitHub cannot be reached, carry on; the check after
			// creating the app still catches a mismatch.
			want = st.KnownFor(org)
		} else {
			want = s.knownPersonal(r)
		}
	}
	cur := s.app()
	if cur != nil {
		same := want != nil && want.ID == cur.ID
		if want == nil && !personal && strings.EqualFold(cur.Owner, org) {
			same = true
		}
		if want == nil && personal && cur.PersonalOwner() && (s.signedInLogin(r) == "" || strings.EqualFold(cur.Owner, s.signedInLogin(r))) {
			same = true
		}
		if same {
			// Already connected there: just sign in or add repositories.
			s.afterConnect(w, r, cur, back, -1)
			return
		}
		// Another account: put the current app aside (it is kept, so
		// switching back is one click too).
		s.switchAway(w, r, actor, cur)
	}
	if want != nil && strings.EqualFold(strings.TrimRight(want.Base, "/"), base) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		n, err := ghapp.NewClient(want.Hosts()).AppInstalls(ctx, want)
		cancel()
		switch {
		case errors.Is(err, ghapp.ErrAppGone):
			// Deleted on GitHub: forget it and create a new one below.
			_ = st.Forget(want.ID)
			s.event("github", actor, "forgot app "+want.Slug+": it no longer exists on GitHub")
		default:
			if err != nil {
				n = -1 // GitHub could not be asked; sign-in will tell
			}
			if err := st.SaveApp(want); err != nil {
				fail("The app could not be connected: " + err.Error())
				return
			}
			s.event("github", actor, "reconnected app "+want.Slug+" ("+want.Owner+")")
			s.afterConnect(w, r, want, back, n)
			return
		}
	}
	if want != nil {
		// A known app that cannot be reused: create a new one for its account.
		org = want.Owner
		if want.PersonalOwner() {
			org = ""
		}
	}
	name := ghapp.AppName(r.FormValue("name"), org, brand.DisplayName)
	state := ghapp.NewState()
	s.conn.addFor(state, org, back)
	m := ghapp.NewManifest(name, base, base)
	h := s.hosts()
	action := h.NewURL(org, state)
	// This page posts to GitHub, so its own policy must allow that.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self' "+h.Web+"; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = authTmpl.ExecuteTemplate(w, "continue", map[string]any{"Action": action, "Manifest": m, "Org": org, "Perms": ghapp.Permissions})
}

// signedInLogin is the GitHub login of this browser, if it signed in.
func (s *server) signedInLogin(r *http.Request) string {
	if se := s.githubSession(r); se != nil {
		return se.user.Login
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		// Signed in with an app that is now put aside.
		if se := s.sess.get(c.Value); se != nil && !se.key {
			return se.user.Login
		}
	}
	return ""
}

// knownPersonal is the known personal app to reuse: the one owned by the
// person signed in here, otherwise the only one there is.
func (s *server) knownPersonal(r *http.Request) *ghapp.App {
	var personal []ghapp.App
	for _, a := range s.cfg.GitHub.Store.Known() {
		if a.PersonalOwner() {
			personal = append(personal, a)
		}
	}
	if login := s.signedInLogin(r); login != "" {
		for _, a := range personal {
			if strings.EqualFold(a.Owner, login) {
				return &a
			}
		}
		return nil
	}
	if len(personal) == 1 {
		return &personal[0]
	}
	return nil
}

// switchAway puts the connected app aside, keeping this browser able to
// finish connecting the other account.
func (s *server) switchAway(w http.ResponseWriter, r *http.Request, actor string, cur *ghapp.App) {
	_ = s.cfg.GitHub.Store.Disconnect()
	s.event("github", actor, "put aside app "+cur.Slug+" ("+cur.Owner+")")
	if old := s.rawSession(r); old == nil || !old.key {
		if old != nil {
			actor = old.user.Login
		}
		ks := s.startKeySession(w, r, actor, "", "while switching GitHub accounts")
		s.keepResume(ks, old)
	}
}

// rawSession is this browser's session even when it cannot act now (a
// GitHub session whose app is disconnected).
func (s *server) rawSession(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	return s.sess.get(c.Value)
}

// keepResume lets a key session started in place of a GitHub session sign
// back in with it when the same app is connected again.
func (s *server) keepResume(ks, old *session) {
	if ks == nil || old == nil || old.key {
		return
	}
	ks.mu.Lock()
	ks.resume = old.id
	ks.mu.Unlock()
	s.sess.save()
}

// resumeGitHub swaps this browser back to the GitHub session it had before
// disconnecting, when that session belongs to app a. It reports the login.
func (s *server) resumeGitHub(w http.ResponseWriter, r *http.Request, a *ghapp.App) (string, bool) {
	ks := s.rawSession(r)
	if ks == nil || !ks.key {
		return "", false
	}
	ks.mu.Lock()
	id := ks.resume
	ks.mu.Unlock()
	if id == "" {
		return "", false
	}
	old := s.sess.get(id)
	if old == nil || old.key || old.appID != a.ID {
		return "", false
	}
	setSessionCookies(w, r, old)
	s.sess.drop(ks.id)
	s.event("sign-in", old.user.Login, "signed in again with GitHub (app reconnected)")
	return old.user.Login, true
}

// afterConnect continues once an app is connected: to GitHub's page for
// choosing repositories when it is installed nowhere yet (installs == 0),
// otherwise straight to sign-in, which GitHub completes without a prompt
// for someone who signed in before.
func (s *server) afterConnect(w http.ResponseWriter, r *http.Request, a *ghapp.App, back string, installs int) {
	if installs == 0 {
		s.goInstall(w, r, a, back)
		return
	}
	login := ""
	if se := s.githubSession(r); se != nil {
		login = se.user.Login
	} else if l, ok := s.resumeGitHub(w, r, a); ok {
		login = l
	}
	if login != "" {
		sep := "?"
		if strings.Contains(back, "?") {
			sep = "&"
		}
		http.Redirect(w, r, back+sep+"done="+url.QueryEscape("Connected to "+a.Owner+". You are signed in as "+login+"."), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/auth/github/login?next="+url.QueryEscape(back), http.StatusSeeOther)
}

// connectCreated receives the app GitHub created and keeps its keys.
func (s *server) connectCreated(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ok, wantOrg, back := s.conn.takeOrg(q.Get("state"))
	if !ok {
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape("this connect link is unknown or expired; start again"), http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	a, err := ghapp.NewClient(s.hosts()).Convert(ctx, q.Get("code"), baseURL(r))
	if err == nil {
		err = s.cfg.GitHub.Store.SaveApp(a)
	}
	if err != nil {
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape("GitHub created the app but its keys could not be kept: "+err.Error()), http.StatusSeeOther)
		return
	}
	s.event("github", a.Owner, "connected app "+a.Slug)
	if wantOrg != "" && !strings.EqualFold(wantOrg, a.Owner) {
		// GitHub created it somewhere else (for example the person may not
		// create apps in that organisation): say so before installing.
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape(fmt.Sprintf("You asked for %s, but GitHub created the app in %s. This usually means you are not an owner of %s (only owners can create apps there: ask one to connect, or to make you an owner). You can use it for %s's own repositories, or disconnect and try again once you can.", wantOrg, a.Owner, wantOrg, a.Owner)), http.StatusSeeOther)
		return
	}
	s.goInstall(w, r, a, back)
}

func (s *server) connectInstalled(w http.ResponseWriter, r *http.Request) {
	s.event("github", "", "app installed or updated")
	done := "The app is installed. Sign in with GitHub to make changes."
	if se := s.githubSession(r); se != nil {
		s.refreshRepos(r.Context(), r, se, 0)
		done = fmt.Sprintf("The app is installed. You can now use %d repositor%s.", len(se.repoMap()), map[bool]string{true: "y", false: "ies"}[len(se.repoMap()) == 1])
	}
	http.Redirect(w, r, "/connect/github?done="+url.QueryEscape(done), http.StatusSeeOther)
}

func (s *server) disconnect(w http.ResponseWriter, r *http.Request) {
	back := safeNext(firstOr(r.FormValue("back"), "/connect/github"))
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		http.Redirect(w, r, back+sep+"problem="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	a := s.app()
	if a == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	prev := s.rawSession(r)
	if err := s.cfg.GitHub.Store.Disconnect(); err != nil {
		http.Redirect(w, r, back+sep+"problem="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	// People signed in with this app are signed out of GitHub here (their
	// sessions wake up if the same app is connected again). This browser
	// stays able to make changes, so the person can connect again at once.
	if prev == nil || !prev.key {
		ks := s.startKeySession(w, r, actor, "", "after disconnecting GitHub")
		s.keepResume(ks, prev)
	}
	s.event("github", actor, "disconnected app "+a.Slug+" ("+a.Owner+")")
	done := "Disconnected from " + a.Owner + ". Connecting " + a.Owner + " again reuses the same app, so nothing new is created on GitHub."
	http.Redirect(w, r, back+sep+"done="+url.QueryEscape(done)+"#github", http.StatusSeeOther)
}

// installPage sends the browser to GitHub's page for choosing the app's
// repositories, remembering that it did so (see installCookie).
func (s *server) installPage(w http.ResponseWriter, r *http.Request) {
	a := s.app()
	if a == nil {
		http.Redirect(w, r, "/connect/github", http.StatusSeeOther)
		return
	}
	s.goInstall(w, r, a, safeNext(firstOr(r.URL.Query().Get("back"), "/connect/github")))
}

// goInstall sends the browser to GitHub's page for choosing repositories;
// GitHub signs the person in on the way back, to back.
func (s *server) goInstall(w http.ResponseWriter, r *http.Request, a *ghapp.App, back string) {
	if back == "" {
		back = "/connect/github"
	}
	http.SetCookie(w, &http.Cookie{Name: installCookie, Value: ghapp.NewState() + "|" + back, Path: "/auth/github", MaxAge: 1800, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureCookie(r)})
	http.Redirect(w, r, a.InstallURL(), http.StatusSeeOther)
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	a := s.app()
	if a == nil {
		http.Redirect(w, r, "/connect/github", http.StatusSeeOther)
		return
	}
	// GitHub sends the person back to the address the app was created
	// with. Start there, so the check made on the way back finds its cookie
	// (opening the console as 127.0.0.1 when the app knows localhost would
	// otherwise fail every sign-in).
	if bu, err := url.Parse(a.Base); err == nil && bu.Host != "" && !strings.EqualFold(bu.Host, r.Host) && r.URL.Query().Get("moved") == "" {
		q := r.URL.Query()
		q.Set("moved", "1")
		http.Redirect(w, r, strings.TrimRight(a.Base, "/")+"/auth/github/login?"+q.Encode(), http.StatusSeeOther)
		return
	}
	state := ghapp.NewState()
	next := r.URL.Query().Get("next")
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		next = "/findings"
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state + "|" + next, Path: "/auth/github", MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureCookie(r)})
	http.Redirect(w, r, a.AuthorizeURL(a.Base+"/auth/github/callback", state), http.StatusSeeOther)
}

func (s *server) callback(w http.ResponseWriter, r *http.Request) {
	a := s.app()
	c, err := r.Cookie(stateCookie)
	state, next, _ := strings.Cut(func() string {
		if err != nil {
			return ""
		}
		return c.Value
	}(), "|")
	q := r.URL.Query()
	fromInstall := false
	if ic, err := r.Cookie(installCookie); err == nil && ic.Value != "" && q.Get("state") == "" && q.Get("installation_id") != "" {
		// GitHub signed the person in while they installed the app.
		fromInstall, next = true, "/connect/github"
		if _, b, ok := strings.Cut(ic.Value, "|"); ok && safeNext(b) == b {
			next = b
		}
		http.SetCookie(w, &http.Cookie{Name: installCookie, Path: "/auth/github", MaxAge: -1})
	}
	if a == nil || (!fromInstall && (state == "" || q.Get("state") != state)) {
		http.Redirect(w, r, "/integrations?problem="+url.QueryEscape("Sign-in timed out. Try again.")+"#github", http.StatusSeeOther)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Path: "/auth/github", MaxAge: -1})
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cl := ghapp.NewClient(a.Hosts())
	tok, err := cl.Exchange(ctx, a, r.URL.Query().Get("code"), a.Base+"/auth/github/callback")
	var user *ghapp.User
	var repos []ghapp.Repo
	if err == nil {
		user, err = cl.Me(ctx, tok.Access)
	}
	if err == nil {
		repos, err = cl.Repos(ctx, tok.Access)
	}
	if err != nil {
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape("sign-in failed: "+err.Error()), http.StatusSeeOther)
		return
	}
	se := &session{id: ghapp.NewState() + ghapp.NewState(), csrf: ghapp.NewState(), user: *user, token: *tok, appID: a.ID, repos: map[string]ghapp.Repo{}, reposAt: time.Now()}
	for _, rp := range repos {
		se.repos[strings.ToLower(rp.FullName)] = rp
	}
	// A sign-in started for a terminal (clilogin.go) goes to that terminal;
	// the browser keeps whatever session it had.
	cliCode, forTerminal := cliLoginCode(next)
	if forTerminal {
		s.sess.put(se)
		s.event("sign-in", user.Login, "signed in with GitHub for a terminal")
	} else {
		// Signing in again from a browser that already had a session replaces it.
		if old := s.session(r); old != nil {
			s.sess.drop(old.id)
		}
		s.sess.put(se)
		setSessionCookies(w, r, se)
		s.event("sign-in", user.Login, "signed in with GitHub")
	}
	if s.cfg.GitHub != nil && s.cfg.GitHub.OnSignIn != nil {
		s.cfg.GitHub.OnSignIn(*user)
	}
	if forTerminal {
		s.cliLoginFinish(w, r, cliCode, se)
		return
	}
	if fromInstall {
		s.event("github", user.Login, "app installed or updated")
		n := len(se.repoMap())
		sep := "?"
		if strings.Contains(next, "?") {
			sep = "&"
		}
		next += sep + "done=" + url.QueryEscape(fmt.Sprintf("The app is installed and you are signed in as %s. You can now use %d repositor%s.", user.Login, n, map[bool]string{true: "y", false: "ies"}[n == 1]))
	}
	if next == "" {
		next = "/findings"
	}
	if !fromInstall && !strings.Contains(next, "done=") {
		// Say it worked: the round trip to GitHub is otherwise invisible.
		u, err := url.Parse(next)
		if err == nil {
			q := u.Query()
			q.Set("done", "Signed in as "+user.Login+".")
			u.RawQuery = q.Encode()
			next = u.String()
		}
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if se := s.session(r); se != nil {
		s.sess.drop(se.id)
		who := se.user.Login
		if se.key {
			who = "start-up key"
		}
		s.event("sign-in", who, "signed out")
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
}

func (s *server) event(kind, actor, detail string) {
	if s.cfg.GitHub != nil && s.cfg.GitHub.OnEvent != nil {
		s.cfg.GitHub.OnEvent(kind, actor, detail)
	}
}

// GitHubToken returns a usable token for a signed-in request (refreshing it
// when it expired), for actions taken on the user's behalf.
func (s *server) GitHubToken(ctx context.Context, r *http.Request) (string, *ghapp.User, error) {
	se := s.githubSession(r)
	a := s.app()
	if se == nil || a == nil {
		return "", nil, errNotSignedIn
	}
	se.mu.Lock()
	tok := se.token
	se.mu.Unlock()
	if tok.Expired() {
		t, err := ghapp.NewClient(a.Hosts()).Refresh(ctx, a, &tok)
		if err != nil {
			return "", nil, errSignInAgain
		}
		se.mu.Lock()
		se.token = *t
		se.mu.Unlock()
		s.sess.save()
		tok = *t
	}
	return tok.Access, &se.user, nil
}

type authErr string

func (e authErr) Error() string { return string(e) }

const (
	errNotSignedIn = authErr("sign in with GitHub first")
	errSignInAgain = authErr("your GitHub sign-in has run out; sign in with GitHub again")
)

var authTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`
{{define "connect"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Connect GitHub</title>{{template "style"}}</head><body><main>
{{template "nav" "integrations"}}<p style="margin:0 0 8px"><a href="/integrations">← Connect</a></p><div class="pagehead"><div><h1>Connect GitHub</h1><div class="sub">Your own private GitHub App: people sign in with GitHub, scan branches and get fix pull requests as themselves.</div></div></div>
{{with .Done}}<div class="banner good">{{.}}</div>{{end}}{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{template "ghstatus" .GH}}
{{with .App}}<details class="card"><summary>About this app</summary><dl>
<dt>App</dt><dd><a href="{{.SettingsURL}}" target="_blank" rel="noopener">{{.Name}}</a> ({{.Slug}}), owned by <strong>{{.Owner}}</strong>{{if .PersonalOwner}} (personal account){{end}}</dd>
<dt>Connected</dt><dd>{{when .CreatedAt}}</dd><dt>Sign-in address</dt><dd class="code">{{.Base}}/auth/github/callback</dd></dl>
<p>A private GitHub App that belongs to you. You can rename it in <a href="{{.SettingsURL}}" target="_blank" rel="noopener">its settings on GitHub</a>.</p></details>
{{else}}<details class="card"><summary>What connecting does</summary><p>This creates a <strong>private GitHub App</strong> that belongs to your account. It asks for:</p>
<ul>{{range $k, $v := .Perms}}<li>{{$k}}: {{$v}}</li>{{end}}</ul><p>Each person sees only the repositories they can open on GitHub.</p></details>{{end}}
</main></body></html>{{end}}
{{define "continue"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Connecting GitHub</title>{{template "style"}}</head><body><main>
{{template "nav" "integrations"}}<h1>Connecting {{if .Org}}{{.Org}}{{else}}your personal account{{end}}</h1>
<div class="card"><p>Taking you to GitHub. It takes two clicks there, once:</p>
<ol><li><strong>Create GitHub App</strong> for {{if .Org}}<strong>{{.Org}}</strong>{{else}}your account{{end}}.</li><li>Choose your repositories, then <strong>Install &amp; Authorize</strong>.</li></ol>
<p>You come back here signed in, with your repositories listed.</p>
<form method="post" action="{{.Action}}" data-submit-now><input type="hidden" name="manifest" value="{{json .Manifest}}"><button type="submit" data-busy="Opening GitHub…">Continue on GitHub</button></form>
<details style="margin-top:12px"><summary class="muted">Permissions the app asks for</summary><ul>{{range $k, $v := .Perms}}<li>{{$k}}: {{$v}}</li>{{end}}</ul></details></div>
</main></body></html>{{end}}`))
