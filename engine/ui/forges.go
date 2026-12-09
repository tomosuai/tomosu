// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// GitLab and Bitbucket on Connect, as close to GitHub as each allows. An
// admin registers the customer's own OAuth application on their GitLab
// (gitlab.com or self-managed) or Bitbucket Cloud workspace, with the
// callback address this page shows, and pastes its id and secret here
// once. People then sign in with their own account: their sign-in decides
// which repositories they can scan (Pre-Merge) and where Accept opens a
// merge request (GitLab) or pull request (Bitbucket), as them. The secret
// stays in the engine's data folder and is never shown again.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

func (s *server) forgeRoutes(mux *http.ServeMux) {
	if s.cfg.Forges == nil {
		return
	}
	mux.HandleFunc("GET /connect/{host}", s.forgeConnectPage)
	mux.HandleFunc("POST /connect/{host}/save", s.forgeSave)
	mux.HandleFunc("POST /connect/{host}/disconnect", s.forgeDisconnect)
	mux.HandleFunc("GET /auth/{host}/login", s.forgeLogin)
	mux.HandleFunc("GET /auth/{host}/callback", s.forgeCallback)
}

// knownForge reports whether host is GitLab or Bitbucket.
func knownForge(host string) bool { return host == forge.GitLab || host == forge.Bitbucket }

// forgeApp is the connected application for host, or nil.
func (s *server) forgeApp(host string) *forge.App {
	if s.cfg.Forges == nil || !knownForge(host) {
		return nil
	}
	return s.cfg.Forges.App(host)
}

// forgeSession is a session signed in with GitLab or Bitbucket.
func (s *server) forgeSession(r *http.Request) *session {
	if se := s.session(r); se != nil && !se.key && se.host != "" {
		return se
	}
	return nil
}

func forgeCallbackURL(r *http.Request, host string) string {
	return baseURL(r) + "/auth/" + host + "/callback"
}

// forgeToken returns the signed-in person's token, refreshing it when it
// expired.
func (s *server) forgeToken(ctx context.Context, r *http.Request, se *session) (string, error) {
	a := s.forgeApp(se.host)
	if a == nil {
		return "", fmt.Errorf("%s is not connected any more", forge.Title(se.host))
	}
	se.mu.Lock()
	tok := se.ftok
	se.mu.Unlock()
	if !tok.Expired() {
		return tok.Access, nil
	}
	nt, err := forge.New(a).Refresh(ctx, tok, forgeCallbackURL(r, se.host))
	if err != nil {
		return "", err
	}
	if nt.Refresh == "" {
		nt.Refresh = tok.Refresh
	}
	se.mu.Lock()
	se.ftok = *nt
	se.mu.Unlock()
	s.sess.save()
	return nt.Access, nil
}

// refreshForgeRepos reads the person's repositories again.
func (s *server) refreshForgeRepos(ctx context.Context, r *http.Request, se *session, maxAge time.Duration) error {
	se.mu.Lock()
	fresh := maxAge > 0 && time.Since(se.reposAt) < maxAge
	se.mu.Unlock()
	if fresh {
		return nil
	}
	a := s.forgeApp(se.host)
	if a == nil {
		return errors.New(se.host + " is not connected")
	}
	tok, err := s.forgeToken(ctx, r, se)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	repos, err := forge.New(a).Repos(ctx, tok)
	if err != nil {
		return err
	}
	m := map[string]ghapp.Repo{}
	for _, rp := range repos {
		m[strings.ToLower(rp.FullName)] = ghRepo(rp)
	}
	se.mu.Lock()
	se.repos, se.reposAt = m, time.Now()
	se.mu.Unlock()
	s.sess.save()
	return nil
}

// ghRepo keeps a forge repository in the session's repository map, so the
// console's access checks treat every host alike.
func ghRepo(rp forge.Repo) ghapp.Repo {
	return ghapp.Repo{FullName: rp.FullName, Private: rp.Private, Push: rp.Push, Admin: rp.Admin}
}

// forgeStatus is what Connect shows for one host.
type forgeStatus struct {
	Host, Title, Word string
	App               *forge.App
	SignedIn          bool
	User              string
	Repos             []string
	Private           int
	CanManage         bool
	Next              string
}

func (s *server) forgeStatuses(r *http.Request, next string) []forgeStatus {
	if s.cfg.Forges == nil {
		return nil
	}
	se := s.session(r)
	canManage := false
	if se != nil {
		canManage = s.isAdmin(se)
	}
	var out []forgeStatus
	for _, h := range forge.Hosts {
		st := forgeStatus{Host: h, Title: forge.Title(h), Word: forge.RequestWord(h), App: s.forgeApp(h), CanManage: canManage, Next: next}
		if se != nil && !se.key && se.host == h {
			st.SignedIn, st.User = true, se.user.Login
			for _, rp := range se.repoMap() {
				st.Repos = append(st.Repos, rp.FullName)
				if rp.Private {
					st.Private++
				}
			}
			sort.Strings(st.Repos)
		}
		out = append(out, st)
	}
	return out
}

func (s *server) forgeConnectPage(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	if !knownForge(host) {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	web := strings.TrimSpace(q.Get("web"))
	a := s.forgeApp(host)
	if web == "" && a != nil {
		web = a.Web
	}
	data := map[string]any{"Product": brand.DisplayName, "Host": host, "Title": forge.Title(host), "Word": forge.RequestWord(host),
		"App": a, "Callback": forgeCallbackURL(r, host), "Scopes": forge.Scopes(host), "Web": firstOr(web, forge.DefaultWeb(host)),
		"Workspace": q.Get("workspace"), "NewAppURL": forge.NewAppURL(host, web, q.Get("workspace")),
		"Problem": q.Get("problem"), "Done": q.Get("done")}
	if se := s.session(r); se != nil {
		data["CanManage"] = s.isAdmin(se)
	}
	for _, st := range s.forgeStatuses(r, "/connect/"+host) {
		if st.Host == host {
			data["S"] = st
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "forgeconnect", data)
}

func (s *server) forgeSave(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	back := "/connect/" + host
	if !knownForge(host) || s.cfg.Forges == nil {
		http.NotFound(w, r)
		return
	}
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	a := forge.App{Host: host, Web: r.FormValue("web"), ClientID: r.FormValue("client_id"), Secret: r.FormValue("secret"), CreatedBy: actor}
	if err := s.cfg.Forges.Save(a); err != nil {
		redirectOr(w, r, back+"?web="+url.QueryEscape(a.Web), http.StatusBadRequest, err.Error(), nil)
		return
	}
	s.event(host, actor, "connected "+forge.Title(host)+" ("+firstOr(strings.TrimSpace(a.Web), forge.DefaultWeb(host))+")")
	if !wantsHTML(r) {
		writeJSON(w, http.StatusOK, map[string]any{"connected": host})
		return
	}
	http.Redirect(w, r, back+"?done="+url.QueryEscape(forge.Title(host)+" is connected. Sign in with "+forge.Title(host)+" to use it."), http.StatusSeeOther)
}

func (s *server) forgeDisconnect(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	back := safeNext(r.FormValue("back"))
	if back == "" {
		back = "/integrations"
	}
	if !knownForge(host) || s.cfg.Forges == nil {
		http.NotFound(w, r)
		return
	}
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	if err := s.cfg.Forges.Delete(host); err != nil {
		redirectOr(w, r, back, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	s.sess.dropHost(host)
	s.event(host, actor, "disconnected "+forge.Title(host))
	redirectOr(w, r, back, http.StatusOK, forge.Title(host)+" is disconnected.", map[string]any{"disconnected": host})
}

func (s *server) forgeLogin(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	a := s.forgeApp(host)
	if a == nil {
		http.Redirect(w, r, "/connect/"+host, http.StatusSeeOther)
		return
	}
	state := ghapp.NewState()
	next := safeNext(r.URL.Query().Get("next"))
	if next == "" {
		next = "/findings"
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state + "|" + next, Path: "/auth/" + host, MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureCookie(r)})
	http.Redirect(w, r, forge.New(a).AuthorizeURL(forgeCallbackURL(r, host), state), http.StatusSeeOther)
}

func (s *server) forgeCallback(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	a := s.forgeApp(host)
	title := forge.Title(host)
	c, err := r.Cookie(stateCookie)
	state, next := "", ""
	if err == nil {
		state, next, _ = strings.Cut(c.Value, "|")
	}
	q := r.URL.Query()
	if a == nil || state == "" || q.Get("state") != state {
		http.Redirect(w, r, "/integrations?problem="+url.QueryEscape("Sign-in timed out. Try again.")+"#"+host, http.StatusSeeOther)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Path: "/auth/" + host, MaxAge: -1})
	if e := q.Get("error"); e != "" {
		http.Redirect(w, r, "/connect/"+host+"?problem="+url.QueryEscape(title+" did not sign you in: "+firstOr(q.Get("error_description"), e)), http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	cl := forge.New(a)
	tok, err := cl.Exchange(ctx, q.Get("code"), forgeCallbackURL(r, host))
	var user *forge.User
	var repos []forge.Repo
	if err == nil {
		user, err = cl.Me(ctx, tok.Access)
	}
	if err == nil {
		repos, err = cl.Repos(ctx, tok.Access)
	}
	if err != nil {
		http.Redirect(w, r, "/connect/"+host+"?problem="+url.QueryEscape("sign-in failed: "+err.Error()), http.StatusSeeOther)
		return
	}
	se := &session{id: ghapp.NewState() + ghapp.NewState(), csrf: ghapp.NewState(), host: host, ftok: *tok,
		user: ghapp.User{Login: user.Login, Name: user.Name}, repos: map[string]ghapp.Repo{}, reposAt: time.Now()}
	for _, rp := range repos {
		se.repos[strings.ToLower(rp.FullName)] = ghRepo(rp)
	}
	// A sign-in started for a terminal (clilogin.go) goes to that terminal;
	// the browser keeps whatever session it had.
	cliCode, forTerminal := cliLoginCode(next)
	if forTerminal {
		s.sess.put(se)
		s.event("sign-in", user.Login, "signed in with "+title+" for a terminal")
	} else {
		if old := s.session(r); old != nil {
			s.sess.drop(old.id)
		}
		s.sess.put(se)
		setSessionCookies(w, r, se)
		s.event("sign-in", user.Login, "signed in with "+title)
	}
	if s.cfg.OnForgeSignIn != nil {
		// The groups (GitLab) or workspaces (Bitbucket) of the repositories
		// the person can push to, for the learning signals' identity section.
		var groups []string
		seen := map[string]bool{}
		for _, rp := range repos {
			if g, _, ok := strings.Cut(rp.FullName, "/"); ok && rp.Push && !seen[strings.ToLower(g)] && len(groups) < 100 {
				seen[strings.ToLower(g)] = true
				groups = append(groups, g)
			}
		}
		s.cfg.OnForgeSignIn(host, *user, groups)
	}
	if forTerminal {
		s.cliLoginFinish(w, r, cliCode, se)
		return
	}
	if next == "" {
		next = "/findings"
	}
	if u, err := url.Parse(next); err == nil {
		qq := u.Query()
		qq.Set("done", fmt.Sprintf("Signed in with %s as %s. You can use %d repositor%s.", title, user.Login, len(repos), map[bool]string{true: "y", false: "ies"}[len(repos) == 1]))
		u.RawQuery = qq.Encode()
		next = u.String()
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

const forgeHTML = `{{define "forgeicon"}}{{if eq . "gitlab"}}<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 21l-9-7 2-9 3 7h8l3-7 2 9z"/></svg>{{else}}<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.5 4h17l-2.6 16H6.1zM9.5 15h5l.8-5H8.7z"/></svg>{{end}}{{end}}
{{define "forgestatus"}}<div class="card panel forgepanel" id="{{.Host}}">
<div class="panel-head"><span class="picon {{.Host}}">{{template "forgeicon" .Host}}</span><div><h2>Code: {{.Title}} <span class="muted" style="font-weight:400">· pre-merge</span></h2><div class="muted">Branch scans, pre-merge findings and fix {{.Word}}s, with your own {{.Title}} application.</div></div>
{{if .SignedIn}}<span class="pill ok">Signed in</span>{{else if .App}}<span class="pill ok">Connected</span>{{else}}<span class="pill">Not connected</span>{{end}}</div>
{{if not .App}}<div class="actrows"><div class="actrow"><span class="picon {{.Host}}">{{template "forgeicon" .Host}}</span><div><strong>Connect {{.Title}}</strong><span class="muted">{{if eq .Host "gitlab"}}gitlab.com or your own GitLab.{{else}}A Bitbucket Cloud workspace.{{end}} Register an application there in a minute, then paste its id and secret.</span></div>
<a class="btn{{if not .CanManage}} secondary{{end}}" href="/connect/{{.Host}}">Connect {{.Title}}</a></div></div>
{{else if not .SignedIn}}<div class="actrows"><div class="actrow"><span class="picon {{.Host}}">{{template "forgeicon" .Host}}</span><div><strong>Sign in with {{.Title}}</strong><span class="muted">To scan your repositories and accept fixes. You only see repositories you can open on {{.Title}} yourself.</span></div>
<a class="btn" href="/auth/{{.Host}}/login?next={{.Next}}" data-busy="Signing in with {{.Title}}…">Sign in with {{.Title}}</a></div></div>
<div class="ghfoot"><span class="muted">Connected to <strong>{{.App.Web}}</strong>.</span>{{if .CanManage}} <a class="btn secondary compact" href="/connect/{{.Host}}">Settings</a>{{end}}</div>
{{else}}<div class="ghrow"><span class="ghstep ok">1</span><div>Signed in as <strong>{{.User}}</strong>.</div></div>
<div class="ghrow"><span class="ghstep {{if .Repos}}ok{{end}}">2</span><div>{{with .Repos}}<strong>{{len .}} repositor{{if eq (len .) 1}}y{{else}}ies{{end}}</strong>{{if $.Private}} ({{$.Private}} private){{end}} available: {{range $i, $r := .}}{{if lt $i 6}}{{if $i}}, {{end}}<span class="code">{{$r}}</span>{{end}}{{end}}{{if gt (len .) 6}} and {{sub (len .) 6}} more{{end}}. <a href="/scan">Scan one →</a>{{else}}<strong>No repositories yet.</strong> You see the ones you are a member of on {{.Title}}.{{end}}</div></div>
<div class="ghfoot"><span class="muted">Connected to <strong>{{.App.Web}}</strong>.</span>{{if .CanManage}} <a class="btn secondary compact" href="/connect/{{.Host}}">Settings</a>{{end}}</div>{{end}}
</div>{{end}}
{{define "forgeconnect"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Connect {{.Title}} · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "integrations"}}
<p><a href="/integrations">← Connect</a></p>
<div class="pagehead"><div><h1>Connect {{.Title}}</h1><div class="sub">Use your own {{.Title}} application, so {{product}} reads code and opens {{.Word}}s only as the person who signed in. {{product}} holds no key that can reach your repositories.</div></div></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
{{with .S}}{{template "forgestatus" .}}{{end}}
{{if .CanManage}}<div class="card"><h2 style="margin-top:0">{{if .App}}Replace the application{{else}}Set it up{{end}}</h2>
<ol class="steps">
{{if eq .Host "gitlab"}}<li><form method="get" action="/connect/gitlab" class="inline forgeweb"><label>Your GitLab <input type="url" name="web" value="{{.Web}}" placeholder="https://gitlab.com"></label> <button type="submit" class="secondary compact">Use this address</button></form> For your own GitLab, put its address here first.</li>
<li>Open <a href="{{.NewAppURL}}" target="_blank" rel="noopener">GitLab → Preferences → Applications ↗</a> (or a group's <em>Settings → Applications</em>) and add a new application.</li>
<li>Name it <strong>{{product}}</strong>. As <strong>Redirect URI</strong> paste <span class="code copyme">{{.Callback}}</span>. Keep <strong>Confidential</strong> ticked. Tick the scopes <span class="code">api</span> and <span class="code">read_user</span>, and save.</li>
{{else}}<li><form method="get" action="/connect/bitbucket" class="inline forgeweb"><label>Your workspace <input type="text" name="workspace" value="{{.Workspace}}" placeholder="from bitbucket.org/WORKSPACE"></label> <button type="submit" class="secondary compact">Use this workspace</button></form></li>
<li>Open <a href="{{.NewAppURL}}" target="_blank" rel="noopener">Bitbucket → workspace settings → OAuth consumers ↗</a> and add a consumer.</li>
<li>Name it <strong>{{product}}</strong>. As <strong>Callback URL</strong> paste <span class="code copyme">{{.Callback}}</span>. Tick <strong>This is a private consumer</strong>, and the permissions {{range $i, $s := .Scopes}}{{if $i}}, {{end}}<strong>{{$s}}</strong>{{end}}. Save.</li>{{end}}
<li>Paste what {{.Title}} shows you:</li></ol>
<form method="post" action="/connect/{{.Host}}/save" class="forgeform"><input type="hidden" name="format" value="html">{{if eq .Host "gitlab"}}<input type="hidden" name="web" value="{{.Web}}">{{end}}
<label>{{if eq .Host "gitlab"}}Application ID{{else}}Key{{end}} <input type="text" name="client_id" required autocomplete="off"></label>
<label>{{if eq .Host "gitlab"}}Secret{{else}}Secret{{end}} <input type="password" name="secret" required autocomplete="new-password"></label>
<button type="submit" data-busy="Connecting…">Connect {{.Title}}</button>
<span class="muted">The secret is kept in this engine's data folder, readable only by the engine, and never shown again.</span></form>
{{if .App}}<form method="post" action="/connect/{{.Host}}/disconnect" class="inline" style="margin-top:14px"><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="/integrations"><button type="submit" class="secondary compact" data-busy="Disconnecting…">Disconnect {{.Title}}</button> <span class="muted">Everyone signed in with {{.Title}} is signed out.</span></form>{{end}}
</div>{{else if not .App}}<div class="banner">An admin connects {{.Title}}. Sign in with GitHub as an admin, or unlock this browser with the start-up key, then come back here.</div>{{end}}
<p class="muted">{{if eq .Host "gitlab"}}Accept opens a merge request that merges when the pipeline passes.{{else}}Accept opens a pull request for review.{{end}}</p>
</main></body></html>{{end}}`

// forgeFor is the GitLab or Bitbucket session that can open a fix request
// for this finding: the finding came from that host, or it names a
// repository the person reaches there. Nil otherwise.
func (s *server) forgeFor(r *http.Request, it *book.Item) *session {
	se := s.forgeSession(r)
	if se == nil || it == nil || s.cfg.FixPRs == nil {
		return nil
	}
	if it.Location.Host != "" {
		if it.Location.Host == se.host {
			return se
		}
		return nil
	}
	if _, ok := se.repoMap()[strings.ToLower(it.Location.Repo)]; ok {
		return se
	}
	return nil
}

// refreshForgePRs checks the signed-in person's host for merges, at most
// once a minute per browser.
func (s *server) refreshForgePRs(r *http.Request) {
	se := s.forgeSession(r)
	if se == nil || s.cfg.FixPRs == nil {
		return
	}
	se.mu.Lock()
	due := time.Since(se.prsAt) > time.Minute
	if due {
		se.prsAt = time.Now()
	}
	se.mu.Unlock()
	if !due {
		return
	}
	tok, err := s.forgeToken(r.Context(), r, se)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	m := se.repoMap()
	_ = s.cfg.FixPRs.RefreshOn(ctx, forge.Bound{C: forge.New(s.forgeApp(se.host)), Tok: tok}, func(repo string) bool {
		_, ok := m[strings.ToLower(repo)]
		return ok
	})
}
