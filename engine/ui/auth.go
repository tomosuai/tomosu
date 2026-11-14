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
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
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
}

const (
	sessionCookie = "eng_session"
	csrfCookie    = "eng_csrf"
	stateCookie   = "eng_state"
	// installCookie marks a browser that went to GitHub's install page from
	// this console, so the sign-in GitHub sends back with the installation
	// (which carries no state) is accepted only here.
	installCookie = "eng_install"
	sessionTTL    = 12 * time.Hour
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
	// person is the name typed on the Settings page by whoever uses a
	// key-unlocked browser. It is recorded next to the key ("Ana (start-up
	// key)"), never instead of it, and kept for the browser's session.
	person  string
	user    ghapp.User
	token   ghapp.Token
	repos   map[string]ghapp.Repo
	expires time.Time
	// mu guards repos and reposAt, which are refreshed from GitHub while
	// the person is signed in (so repositories added to the app show up).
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
}

func (ss *sessions) get(id string) *session {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	s := ss.m[id]
	if s == nil || time.Now().After(s.expires) {
		delete(ss.m, id)
		return nil
	}
	return s
}

func (ss *sessions) put(s *session) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for id, o := range ss.m {
		if time.Now().After(o.expires) {
			delete(ss.m, id)
		}
	}
	ss.m[s.id] = s
}

func (ss *sessions) drop(id string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	delete(ss.m, id)
}

// connecting holds the state of Connect flows in progress.
type connecting struct {
	mu  sync.Mutex
	m   map[string]time.Time
	org map[string]string // the organisation asked for, by state
}

func (c *connecting) add(state string) { c.addFor(state, "") }

func (c *connecting) addFor(state, org string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[state] = time.Now()
	if c.org == nil {
		c.org = map[string]string{}
	}
	c.org[state] = org
}

func (c *connecting) take(state string) bool {
	ok, _ := c.takeOrg(state)
	return ok
}

// takeOrg uses a state once and returns the organisation that was asked for.
func (c *connecting) takeOrg(state string) (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.m[state]
	org := c.org[state]
	delete(c.m, state)
	delete(c.org, state)
	return ok && time.Since(at) < 30*time.Minute, org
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
	if se == nil || (!se.key && s.app() == nil) {
		return nil
	}
	if se.accessKey != "" && (s.cfg.Keys == nil || !s.cfg.Keys.Has(se.accessKey)) {
		s.sess.drop(se.id)
		return nil
	}
	return se
}

// githubSession is a session signed in with GitHub (not a key unlock).
func (s *server) githubSession(r *http.Request) *session {
	if se := s.session(r); se != nil && !se.key {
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
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", "", false
	}
	if s.cfg.Token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.Token)) == 1 {
		return "machine key", "", true
	}
	if s.cfg.Keys != nil {
		if k, ok := s.cfg.Keys.Check(tok); ok {
			return "key: " + k.Name, k.ID, true
		}
	}
	return "", "", false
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
	defer se.mu.Unlock()
	if se.person == name {
		return false
	}
	se.person = name
	return true
}

func (s *server) isAdmin(se *session) bool {
	if se.key {
		return true
	}
	// The person who owns a personal app is an admin here.
	if a := s.app(); a != nil && a.PersonalOwner() && strings.EqualFold(a.Owner, se.user.Login) {
		return true
	}
	admins := []string(nil)
	if s.cfg.GitHub != nil && s.cfg.GitHub.Admins != nil {
		admins = s.cfg.GitHub.Admins()
	}
	for _, a := range admins {
		if strings.EqualFold(strings.TrimPrefix(a, "@"), se.user.Login) {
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
// For a repository the app is installed on, GitHub decides: they need push
// access to it (being an admin here does not widen that). For code that is
// not in such a repository, admins and anyone with push access somewhere
// may act.
func (s *server) canWrite(se *session, repo string) bool {
	if se.key {
		return true
	}
	if repo != "" {
		if r, ok := se.repoMap()[strings.ToLower(ghapp.NormalizeRepo(repo, s.hosts().Web))]; ok {
			return r.Push
		}
	}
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
	if name, ok := s.machineKeyName(r); ok {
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
	switch {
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
	mux.HandleFunc("POST /auth/logout", s.logout)
}

// me tells the page who is signed in, so it can show the right controls.
func (s *server) me(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"github_connected": s.app() != nil, "signed_in": false, "unlocked": false, "can_change": false, "setup_open": s.setupOpen(r)}
	if a := s.app(); a != nil {
		out["app"] = a.Slug
		out["login_url"] = "/auth/github/login"
	}
	if se := s.session(r); se != nil {
		out["can_change"] = true
		if se.key {
			out["unlocked"], out["user"], out["admin"] = true, sessionActor(se), true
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
	data := map[string]any{"App": s.app(), "Base": baseURL(r), "Product": brand.DisplayName,
		"Problem": r.URL.Query().Get("problem"), "Done": r.URL.Query().Get("done"), "Web": s.hosts().Web, "Perms": ghapp.Permissions,
		"GH": s.ghStatus(r, "/connect/github"), "Move": r.URL.Query().Get("move") == "1", "Where": r.URL.Query().Get("where")}
	if se := s.githubSession(r); se != nil {
		data["User"] = se.user.Login
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = authTmpl.ExecuteTemplate(w, "connect", data)
}

// connectStart checks who is asking, then shows the button that sends the
// app description to GitHub.
func (s *server) connectStart(w http.ResponseWriter, r *http.Request) {
	if s.cfg.GitHub == nil {
		http.Error(w, "GitHub connection is not available here", http.StatusNotFound)
		return
	}
	if !s.authorized(r) {
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape("unlock this browser first (or sign in with GitHub as an admin)"), http.StatusSeeOther)
		return
	}
	base := strings.TrimRight(firstOr(r.FormValue("base"), baseURL(r)), "/")
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape("the console address must look like http://host:port"), http.StatusSeeOther)
		return
	}
	if r.FormValue("where") == "org" && strings.TrimSpace(r.FormValue("org")) == "" {
		http.Redirect(w, r, "/connect/github?where=org&problem="+url.QueryEscape("Type the organisation's name as it appears on GitHub, or choose My personal account."), http.StatusSeeOther)
		return
	}
	if r.FormValue("where") == "personal" {
		r.Form.Set("org", "")
	}
	org := ghapp.NormalizeOrg(r.FormValue("org"))
	if org != "" {
		back := "/connect/github?where=org&problem="
		if strings.ContainsAny(org, " \t") {
			http.Redirect(w, r, back+url.QueryEscape(fmt.Sprintf("GitHub organisation names have no spaces. Use the name from its address, github.com/NAME (for example %q).", strings.Join(strings.Fields(org), "-"))), http.StatusSeeOther)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		login, kind, err := ghapp.NewClient(s.hosts()).Account(ctx, org)
		cancel()
		switch {
		case errors.Is(err, ghapp.ErrNoAccount):
			http.Redirect(w, r, back+url.QueryEscape(fmt.Sprintf("GitHub has no organisation called %q. Use the name from its address, github.com/NAME.", org)), http.StatusSeeOther)
			return
		case err == nil && kind == "User":
			http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape(fmt.Sprintf("%q is a personal account, not an organisation. Choose \"In my personal account only\" for it.", login)), http.StatusSeeOther)
			return
		case err == nil:
			org = login // GitHub's exact spelling
		}
		// If GitHub cannot be reached, carry on; the check after creating
		// the app still catches a mismatch.
	}
	r.Form.Set("org", org)
	name := ghapp.AppName(r.FormValue("name"), r.FormValue("org"), brand.DisplayName)
	state := ghapp.NewState()
	s.conn.addFor(state, org)
	m := ghapp.NewManifest(name, base, base)
	h := s.hosts()
	action := h.NewURL(strings.TrimSpace(r.FormValue("org")), state)
	// This page posts to GitHub, so its own policy must allow that.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self' "+h.Web+"; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = authTmpl.ExecuteTemplate(w, "continue", map[string]any{"Action": action, "Manifest": m, "Org": r.FormValue("org"), "Perms": ghapp.Permissions})
}

// connectCreated receives the app GitHub created and keeps its keys.
func (s *server) connectCreated(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ok, wantOrg := s.conn.takeOrg(q.Get("state"))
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
		http.Redirect(w, r, "/connect/github?move=1&problem="+url.QueryEscape(fmt.Sprintf("You asked for %s, but GitHub created the app in %s. This usually means you are not an owner of %s (only owners can create apps there: ask one to connect, or to make you an owner). Move it below, or use it for %s's own repositories.", wantOrg, a.Owner, wantOrg, a.Owner)), http.StatusSeeOther)
		return
	}
	s.goInstall(w, r, a)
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
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	a := s.app()
	if err := s.cfg.GitHub.Store.Disconnect(); err != nil {
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	s.sess.mu.Lock()
	s.sess.m = map[string]*session{}
	s.sess.mu.Unlock()
	// This browser stays able to make changes, so the person can connect
	// again (for example in an organisation) without hunting for a key.
	s.startKeySession(w, r, actor, "", "after disconnecting GitHub")
	done := "Disconnected. This browser can still make changes, so you can connect again now."
	where := r.FormValue("where")
	if r.FormValue("move") == "1" && where == "" {
		where = "org"
	}
	switch where {
	case "org":
		done = "Disconnected. Now type the organisation's name below and create the app there."
	case "personal":
		done = "Disconnected. Now create the app in your personal account below."
	}
	if a != nil {
		done += " The app still exists on GitHub; delete it at " + a.SettingsURL()
	}
	s.event("github", actor, "disconnected")
	next := "/connect/github?done=" + url.QueryEscape(done)
	if where == "org" || where == "personal" {
		next += "&where=" + where
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// installPage sends the browser to GitHub's page for choosing the app's
// repositories, remembering that it did so (see installCookie).
func (s *server) installPage(w http.ResponseWriter, r *http.Request) {
	a := s.app()
	if a == nil {
		http.Redirect(w, r, "/connect/github", http.StatusSeeOther)
		return
	}
	s.goInstall(w, r, a)
}

func (s *server) goInstall(w http.ResponseWriter, r *http.Request, a *ghapp.App) {
	http.SetCookie(w, &http.Cookie{Name: installCookie, Value: ghapp.NewState(), Path: "/auth/github", MaxAge: 1800, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureCookie(r)})
	http.Redirect(w, r, a.InstallURL(), http.StatusSeeOther)
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	a := s.app()
	if a == nil {
		http.Redirect(w, r, "/connect/github", http.StatusSeeOther)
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
		http.SetCookie(w, &http.Cookie{Name: installCookie, Path: "/auth/github", MaxAge: -1})
	}
	if a == nil || (!fromInstall && (state == "" || q.Get("state") != state)) {
		http.Redirect(w, r, "/connect/github?problem="+url.QueryEscape("the sign-in could not be verified; try again"), http.StatusSeeOther)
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
	se := &session{id: ghapp.NewState() + ghapp.NewState(), csrf: ghapp.NewState(), user: *user, token: *tok, repos: map[string]ghapp.Repo{}, reposAt: time.Now(), expires: time.Now().Add(sessionTTL)}
	for _, rp := range repos {
		se.repos[strings.ToLower(rp.FullName)] = rp
	}
	s.sess.put(se)
	sec := secureCookie(r)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: se.id, Path: "/", MaxAge: int(sessionTTL.Seconds()), HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: sec})
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: se.csrf, Path: "/", MaxAge: int(sessionTTL.Seconds()), SameSite: http.SameSiteStrictMode, Secure: sec})
	s.event("sign-in", user.Login, "signed in with GitHub")
	if fromInstall {
		s.event("github", user.Login, "app installed or updated")
		n := len(se.repoMap())
		next += "?done=" + url.QueryEscape(fmt.Sprintf("The app is installed and you are signed in as %s. You can now use %d repositor%s.", user.Login, n, map[bool]string{true: "y", false: "ies"}[n == 1]))
	}
	if next == "" {
		next = "/findings"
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
	if se.token.Expired() {
		t, err := ghapp.NewClient(a.Hosts()).Refresh(ctx, a, &se.token)
		if err != nil {
			return "", nil, err
		}
		se.token = *t
	}
	return se.token.Access, &se.user, nil
}

type authErr string

func (e authErr) Error() string { return string(e) }

const errNotSignedIn = authErr("sign in with GitHub first")

var authTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`
{{define "connect"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Connect GitHub</title>{{template "style"}}</head><body><main>
{{template "nav" "integrations"}}<p><a href="/integrations">← Integrations</a></p><h1>Connect GitHub</h1>
{{with .Done}}<div class="banner good">{{.}}</div>{{end}}{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{template "ghstatus" .GH}}
{{with .App}}{{if and $.Move .PersonalOwner}}<div class="card" style="border-color:var(--accent)"><h2 style="margin-top:0">Move the app to an organisation</h2>
<p>GitHub cannot move a private app between accounts, so this takes two clicks: disconnect this one, then create a new app in the organisation (the next page asks for its name). This browser stays able to make changes in between.</p>
<form method="post" action="/connect/github/disconnect"><input type="hidden" name="move" value="1"><button type="submit">Disconnect and create the app in an organisation</button></form>
<div class="muted" style="margin-top:8px">Afterwards, delete the old app in <a href="{{.SettingsURL}}" target="_blank" rel="noopener">its settings on GitHub</a> (Advanced → Delete GitHub App).</div></div>{{end}}
<details class="card"><summary>About this app</summary><dl>
<dt>App</dt><dd><a href="{{.SettingsURL}}" target="_blank" rel="noopener">{{.Name}}</a> ({{.Slug}}), owned by <strong>{{.Owner}}</strong>{{if .PersonalOwner}} (personal account){{end}}</dd>
<dt>Connected</dt><dd>{{when .CreatedAt}}</dd><dt>Sign-in address</dt><dd class="code">{{.Base}}/auth/github/callback</dd></dl>
<p>Its keys are kept in this engine's data folder only. In <a href="{{.SettingsURL}}" target="_blank" rel="noopener">its settings on GitHub</a> you can rename it, or tick "Enable Device Flow" to sign in from a terminal without a browser.</p>
<form method="post" action="/connect/github/disconnect"><button class="secondary" type="submit">Disconnect</button></form></details>
{{else}}<div class="card"><p>This creates a <strong>private GitHub App</strong> that belongs to you. GitHub returns its keys to this engine only; they are never sent to us. The app asks for:</p>
<ul>{{range $k, $v := .Perms}}<li>{{$k}}: {{$v}}</li>{{end}}</ul><p>Its webhook is off, so GitHub sends nothing anywhere. After it is created you choose which repositories it may use, then people sign in with GitHub instead of using a key.</p>
<form method="post" action="/connect/github/start">
<fieldset style="border:0;padding:0;margin:0 0 10px"><legend style="font-weight:600;margin-bottom:6px">Where are the repositories you want to scan?</legend>
<label style="display:flex;gap:8px;align-items:center;font-weight:400"><input type="radio" name="where" value="org"{{if ne $.Where "personal"}} checked{{end}} style="width:auto"> In a GitHub organisation (recommended)</label>
<input type="text" name="org" placeholder="name from its address: github.com/NAME" aria-label="Organisation name" style="margin:4px 0 8px 26px;width:calc(100% - 26px)"{{if eq $.Where "org"}} autofocus{{end}}>
<label style="display:flex;gap:8px;align-items:center;font-weight:400"><input type="radio" name="where" value="personal"{{if eq $.Where "personal"}} checked{{end}} style="width:auto"> In my personal account only</label>
<div class="muted" style="margin-top:6px">GitHub only lets a private app be installed where it is created, so this decides which repositories you can choose later. For an organisation you need to be an owner, or an owner approves the request. Private repositories are included either way.</div></fieldset>
<details><summary class="muted">More options</summary>
<label>App name (optional; people see it when GitHub asks them to authorise sign-in)<input type="text" name="name" maxlength="34" placeholder="{{.Product}} for your-org"></label>
<div class="muted" style="margin:-4px 0 10px">Left empty, it is "{{.Product}} for" plus the organisation's name. Names are unique across GitHub; you can rename the app later on GitHub.</div>
<label>Address of this console, as people open it<input type="text" name="base" value="{{.Base}}"></label></details>

<button type="submit">Continue</button></form></div>{{end}}
</main></body></html>{{end}}
{{define "continue"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Create the app on GitHub</title>{{template "style"}}</head><body><main>
{{template "nav" "integrations"}}<h1>Create the app on GitHub</h1>
<div class="card"><p>GitHub will show the app {{if .Org}}for <strong>{{.Org}}</strong>{{else}}in your personal account{{end}} with the permissions below. Then it takes two clicks on GitHub:</p>
<ol><li><strong>Create GitHub App</strong>.</li><li>Choose <strong>All repositories</strong> (recommended: every repository{{if .Org}} in {{.Org}}{{end}}, private ones too, and new ones later) or <em>Only select repositories</em>, then <strong>Install &amp; Authorize</strong>.</li></ol>
<p>You come back here signed in, with your repositories listed. Each person only ever sees the repositories they can open on GitHub themselves, and no code is copied until someone scans a branch.</p>
<ul>{{range $k, $v := .Perms}}<li>{{$k}}: {{$v}}</li>{{end}}</ul>
<form method="post" action="{{.Action}}"><input type="hidden" name="manifest" value="{{json .Manifest}}"><button type="submit">Create the app on GitHub</button></form></div>
</main></body></html>{{end}}`))
