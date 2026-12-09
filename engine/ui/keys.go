// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// First-time setup and access keys.
//
// First-time setup: while nobody can sign in yet (GitHub is not connected
// and no access key exists), a browser on the computer that runs the engine
// may start setup without a key. From any other computer the console stays
// view-only until setup is done.
//
// Access keys: admins create named keys in Settings → Access keys (or with
// the `keys` command) for scripts, CI and installs. A key is shown once;
// only its hash is kept.

import (
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/accesskeys"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

func (s *server) keyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /setup", s.setupStart)
	mux.HandleFunc("GET /settings/keys", s.keysPage)
	mux.HandleFunc("POST /settings/keys", s.keyCreate)
	mux.HandleFunc("POST /settings/keys/{id}/revoke", s.keyRevoke)
	mux.HandleFunc("GET /api/keys", s.apiKeys)
	mux.HandleFunc("POST /api/keys", s.keyCreate)
	mux.HandleFunc("DELETE /api/keys/{id}", s.keyRevoke)
}

// fromThisComputer says whether the request comes straight from the
// engine's own computer (not through a proxy), or the console is known to
// be reachable only from it. Either way the browser must have asked for the
// console by a local name (localHost): a web page whose own host name
// points at 127.0.0.1 (DNS rebinding) is not the person at this computer
// (security review S5).
func (s *server) fromThisComputer(r *http.Request) bool {
	if !s.localHost(r) {
		return false
	}
	return s.cfg.LocalConsole || directLocal(r)
}

// directLocal says the request comes straight from a loopback address, not
// through a proxy.
func directLocal(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-Ip") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// localHost says the browser asked for the console by a name of this
// computer: localhost, a loopback address, or a name in run.console_hosts.
func (s *server) localHost(r *http.Request) bool {
	host := strings.ToLower(strings.TrimSpace(r.Host))
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	if ip := net.ParseIP(name); ip != nil && ip.IsLoopback() {
		return true
	}
	if s.cfg.ConsoleHosts != nil {
		for _, h := range s.cfg.ConsoleHosts() {
			h = strings.ToLower(strings.TrimSpace(h))
			if h != "" && (h == host || strings.Trim(h, "[]") == name) {
				return true
			}
		}
	}
	return false
}

// setupOpen says whether this browser may start first-time setup without a
// key: nobody can sign in yet, and it is the person at the engine's own
// computer, straight from a loopback address. A console that is only
// declared local (--local-console, a published container port) uses the
// one-time unlock link the engine prints at start instead, so an exposed
// port never hands out an admin session.
func (s *server) setupOpen(r *http.Request) bool {
	if s.app() != nil || (s.cfg.Keys != nil && s.cfg.Keys.Any()) {
		return false
	}
	return s.localHost(r) && directLocal(r)
}

// sameSite rejects form posts started by another web site.
func sameSite(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		u, err := url.Parse(o)
		return err == nil && strings.EqualFold(u.Host, r.Host)
	}
	return true
}

func (s *server) setupStart(w http.ResponseWriter, r *http.Request) {
	if !sameSite(r) {
		http.Error(w, "setup must be started from the console itself", http.StatusForbidden)
		return
	}
	if !s.setupOpen(r) {
		http.Redirect(w, r, "/unlock?problem="+url.QueryEscape("Use a key, or sign in with GitHub."), http.StatusSeeOther)
		return
	}
	s.startKeySession(w, r, "first-time setup", "", "for first-time setup on the engine's computer")
	next := "/connect/github"
	if s.cfg.GitHub == nil {
		next = safeNext(r.FormValue("next"))
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// keyAdmin says whether this request may see and change access keys
// (reading needs no CSRF token; changes go through allow).
func (s *server) keyAdmin(r *http.Request) bool {
	if _, scope, ok := s.machineKeyScope(r); ok {
		return scope == accesskeys.ScopeAdmin
	}
	se := s.session(r)
	return se != nil && s.isAdmin(se)
}

func (s *server) keysPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.renderKeys(w, r, http.StatusOK, map[string]any{"Problem": q.Get("problem"), "Done": q.Get("done")})
}

func (s *server) renderKeys(w http.ResponseWriter, r *http.Request, code int, data map[string]any) {
	data["Product"], data["Binary"] = brand.DisplayName, brand.BinaryName
	data["Admin"] = s.keyAdmin(r)
	if se := s.githubSession(r); se != nil && data["Admin"] != true {
		data["SignedInAs"] = se.user.Login
	}
	data["Available"] = s.cfg.Keys != nil
	if s.cfg.Keys != nil && data["Admin"] == true {
		data["Keys"] = s.cfg.Keys.List()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = keysTmpl.ExecuteTemplate(w, "keys", data)
}

func (s *server) apiKeys(w http.ResponseWriter, r *http.Request) {
	if !s.keyAdmin(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "only admins can list access keys"})
		return
	}
	if s.cfg.Keys == nil {
		writeJSON(w, http.StatusOK, map[string]any{"keys": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": s.cfg.Keys.List()})
}

func (s *server) keyCreate(w http.ResponseWriter, r *http.Request) {
	html := wantsHTML(r)
	fail := func(code int, msg string) {
		if html {
			s.renderKeys(w, r, code, map[string]any{"Problem": msg, "Name": r.FormValue("name")})
			return
		}
		writeJSON(w, code, map[string]string{"error": msg})
	}
	if s.cfg.Keys == nil {
		fail(http.StatusNotFound, "access keys need the running engine")
		return
	}
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		fail(http.StatusUnauthorized, msg)
		return
	}
	exp, err := accesskeys.ParseExpiry(r.FormValue("expires"), time.Now())
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	secret, k, err := s.cfg.Keys.CreateWith(r.FormValue("name"), actor, r.FormValue("scope"), exp)
	if err != nil {
		code := http.StatusInternalServerError
		if err == accesskeys.ErrName || err == accesskeys.ErrScope || exp != nil {
			code = http.StatusBadRequest
		}
		fail(code, err.Error())
		return
	}
	s.event("access", actor, "access key created: "+k.Name+" (scope "+k.Scope+")")
	if html {
		s.renderKeys(w, r, http.StatusOK, map[string]any{"NewKey": secret, "NewName": k.Name})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": secret, "id": k.ID, "name": k.Name, "created": k.Created,
		"note": "This key is shown once. Keep it in your secret store; send it as 'Authorization: Bearer <key>'."})
}

func (s *server) keyRevoke(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Keys == nil {
		redirectOr(w, r, "/settings/keys", http.StatusNotFound, "access keys need the running engine", nil)
		return
	}
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		redirectOr(w, r, "/settings/keys", http.StatusUnauthorized, msg, nil)
		return
	}
	k, found, err := s.cfg.Keys.Revoke(r.PathValue("id"))
	switch {
	case err != nil:
		redirectOr(w, r, "/settings/keys", http.StatusBadRequest, err.Error(), nil)
	case !found:
		redirectOr(w, r, "/settings/keys", http.StatusNotFound, "no such key", nil)
	default:
		s.event("access", actor, "access key revoked: "+k.Name)
		redirectOr(w, r, "/settings/keys", http.StatusOK, "Revoked "+k.Name+". It stops working immediately.", nil)
	}
}

var keysTmpl = template.Must(template.Must(pageTmpl.Clone()).Funcs(template.FuncMap{
	"when": func(t *time.Time) string {
		if t == nil {
			return "never"
		}
		return t.Local().Format("2006-01-02 15:04")
	},
	"day": func(t time.Time) string { return t.Local().Format("2006-01-02") },
}).Parse(`{{define "keys"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Access keys · {{.Product}}</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "settings"}}
<p><a href="/settings">← Settings</a></p>
<div class="pagehead"><div><h1>Access keys</h1><div class="sub">For scripts and CI. A key acts as an admin, is shown once, and can be revoked at any time.</div></div></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
{{with .NewKey}}<div class="banner good" id="newkeybox" data-once="/settings/keys" data-after-copy="Key &quot;{{$.NewName}}&quot; copied. It is listed below and will not be shown again; revoke it there if it is ever lost."><strong>Key "{{$.NewName}}" created.</strong> Copy it now; it will not be shown again.
<div style="display:flex;gap:8px;align-items:center;margin-top:8px"><input id="newkey" class="code" readonly value="{{.}}" style="flex:1"><button type="button" data-copy="newkey" data-then="newkeybox">Copy</button><button type="button" class="secondary" data-dismiss="newkeybox">Done</button></div>
<div class="muted" style="margin-top:6px">Use it as <span class="code">Authorization: Bearer &lt;key&gt;</span>, or type it once on the unlock page.</div></div>{{end}}
{{if not .Available}}<div class="card">Access keys are managed by the running engine (<span class="code">{{.Binary}} run</span>).</div>
{{else if .SignedInAs}}<div class="card">You are signed in as <strong>{{.SignedInAs}}</strong>, but only admins can manage access keys.
<div style="display:flex;gap:8px;margin-top:12px;flex-wrap:wrap"><a class="btn" href="/auth/github/login?next=/settings/keys">Sign in again to refresh my access</a><a class="btn secondary" href="/unlock?next=/settings/keys&amp;key=1">Use a key instead</a></div>
<div class="muted" style="margin-top:8px">Signing in again picks up repositories added to the app since you last signed in. A key is the start-up key or an access key someone made for you.</div></div>
{{else if not .Admin}}<div class="card">Only admins can see and create access keys. <a href="/unlock?next=/settings/keys">Sign in or unlock</a> first.</div>
{{else}}<div class="card"><form method="post" action="/settings/keys" class="grid2" style="align-items:end"><input type="hidden" name="format" value="html">
<label>Name<input name="name" maxlength="60" required placeholder="for example CI, or installer" value="{{.Name}}"></label>
<label>What it may do<select name="scope"><option value="read">Read: look at findings and data</option><option value="write">Write: also accept, reject, scan and open fix pull requests</option><option value="admin" selected>Admin: everything, settings and keys too</option></select></label>
<label>Expires<select name="expires"><option value="never">Never</option><option value="30d">In 30 days</option><option value="90d">In 90 days</option><option value="365d">In a year</option></select></label>
<button type="submit">Create key</button></form></div>
<div class="card table" style="margin-top:16px"><table><tr><th>Name</th><th>Key</th><th>May</th><th>Expires</th><th>Created</th><th>By</th><th>Last used</th><th></th></tr>
{{range .Keys}}<tr><td>{{.Name}}</td><td class="code">{{.Prefix}}…</td><td>{{.Scope}}</td><td>{{if .Expires}}{{day .Expires}}{{else}}never{{end}}</td><td>{{day .Created}}</td><td>{{.CreatedBy}}</td><td>{{when .LastUsed}}</td>
<td><div class="icons"><form method="post" action="/settings/keys/{{.ID}}/revoke"><input type="hidden" name="format" value="html"><button class="ib no" type="submit" title="Revoke {{.Name}}" aria-label="Revoke"><svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg></button></form></div></td></tr>
{{else}}<tr><td colspan="8" class="muted">No access keys yet.</td></tr>{{end}}</table></div>{{end}}
<p class="muted">From a terminal on the engine's computer: <span class="code">{{.Binary}} keys create --name CI --scope write --expires 90d</span>, <span class="code">{{.Binary}} keys list</span>, <span class="code">{{.Binary}} keys revoke &lt;id&gt;</span>.</p>
</main></body></html>{{end}}`))
