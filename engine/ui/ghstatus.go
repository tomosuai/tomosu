// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// One GitHub status box, the same on every page that needs GitHub (Scan a
// branch, Integrations, Connect GitHub): whether the app is connected and
// where it can be installed, who is signed in, and which repositories they
// can use. The repositories are re-read from GitHub while the person is
// signed in, so repositories added to the app show up without signing in
// again.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// reposMaxAge is how long a signed-in person's repository list is used
// before it is read from GitHub again.
const reposMaxAge = 20 * time.Second

// permsMaxAge is how old a person's repository list may be when they make a
// change; an older one is read again first (security review S3).
var permsMaxAge = time.Minute

// refreshRepos re-reads the repositories this person can reach through the
// app when the list is older than maxAge (0 forces it). An error keeps the
// previous list for showing pages and is returned, so a change can be
// refused instead of trusting the old list.
func (s *server) refreshRepos(ctx context.Context, r *http.Request, se *session, maxAge time.Duration) error {
	if se == nil || se.key {
		return nil
	}
	if se.host != "" {
		return s.refreshForgeRepos(ctx, r, se, maxAge)
	}
	se.mu.Lock()
	fresh := maxAge > 0 && time.Since(se.reposAt) < maxAge
	se.mu.Unlock()
	if fresh {
		return nil
	}
	a := s.app()
	if a == nil {
		return errors.New("GitHub is not connected")
	}
	tok, _, err := s.GitHubToken(ctx, r)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	repos, err := ghapp.NewClient(a.Hosts()).Repos(ctx, tok)
	if err != nil {
		return err
	}
	m := make(map[string]ghapp.Repo, len(repos))
	for _, rp := range repos {
		m[strings.ToLower(rp.FullName)] = rp
	}
	se.mu.Lock()
	se.repos, se.reposAt = m, time.Now()
	se.mu.Unlock()
	s.sess.save()
	return nil
}

// GHStatus is what the GitHub status box shows.
type GHStatus struct {
	Connected                  bool
	Owner, InstallURL, Setting string
	Personal                   bool
	SignedIn                   bool
	User                       string
	Admin                      bool
	Repos                      []ghapp.Repo
	Private                    int
	Next                       string
	// CanManage: this browser may disconnect or reconnect the app.
	CanManage bool
	// Known are the apps connected here before, offered for reconnecting
	// in one click (nothing new is created on GitHub).
	Known []KnownApp
	// Open shows the account choice without a click (the Connect page).
	Open bool
}

// KnownApp is an app this engine connected before.
type KnownApp struct {
	ID       int64
	Owner    string
	Personal bool
}

// ghStatus builds the box for this request (refreshing the repositories).
func (s *server) ghStatus(r *http.Request, next string) GHStatus {
	st := GHStatus{Next: next}
	a := s.app()
	if a == nil {
		if s.cfg.GitHub != nil && s.cfg.GitHub.Store != nil {
			seen := map[string]bool{}
			for _, k := range s.cfg.GitHub.Store.Known() {
				if o := strings.ToLower(k.Owner); !seen[o] {
					seen[o] = true
					st.Known = append(st.Known, KnownApp{ID: k.ID, Owner: k.Owner, Personal: k.PersonalOwner()})
				}
			}
		}
		return st
	}
	if se := s.session(r); se != nil && s.isAdmin(se) {
		st.CanManage = true
	}
	st.Connected, st.Owner, st.InstallURL, st.Setting, st.Personal = true, a.Owner, "/connect/github/install?back="+url.QueryEscape(next), a.SettingsURL(), a.PersonalOwner()
	se := s.githubSession(r)
	if se == nil {
		return st
	}
	s.refreshRepos(r.Context(), r, se, reposMaxAge)
	st.SignedIn, st.User, st.Admin = true, se.user.Login, s.isAdmin(se)
	for _, rp := range se.repoMap() {
		st.Repos = append(st.Repos, rp)
		if rp.Private {
			st.Private++
		}
	}
	sort.Slice(st.Repos, func(i, j int) bool {
		return strings.ToLower(st.Repos[i].FullName) < strings.ToLower(st.Repos[j].FullName)
	})
	return st
}

// ghStatusHTML is the shared box. Pages include it with
// {{template "ghstatus" .GH}}.
//
// Not connected, it is one button, Sign in with GitHub, which opens the
// only choice there is: an organisation or your personal account (or, in
// one click, an account connected here before). Connected, it shows who is
// signed in and which repositories they can use, and one Disconnect.
const ghStatusHTML = `{{define "ghicon"}}<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z"/></svg>{{end}}
{{define "ghstatus"}}<div class="card ghstatus panel" id="github" data-ghstatus>
<div class="panel-head"><span class="picon gh">{{template "ghicon"}}</span><div><h2>Code: GitHub <span class="muted" style="font-weight:400">· pre-merge</span></h2><div class="muted">Branch scans, pre-merge findings and fix pull requests, with your own private GitHub App.</div></div>
{{if .SignedIn}}<span class="pill ok">Signed in</span>{{else if .Connected}}<span class="pill ok">Connected</span>{{else}}<span class="pill">Not connected</span>{{end}}</div>
{{if not .Connected}}<div class="actrows">
{{range .Known}}<form method="post" action="/connect/github/start" class="actrow"><input type="hidden" name="app" value="{{.ID}}"><input type="hidden" name="back" value="{{$.Next}}"><span class="picon gh">{{template "ghicon"}}</span>
<div><strong>Continue with {{.Owner}}</strong><span class="muted">{{if .Personal}}Personal account{{else}}Organisation{{end}}, connected here before. Nothing new is created on GitHub.</span></div>
<button type="submit" data-busy="Connecting {{.Owner}}…">Continue</button></form>{{end}}
<form method="post" action="/connect/github/start" class="actrow"><input type="hidden" name="where" value="org"><input type="hidden" name="back" value="{{.Next}}"><span class="picon"><svg viewBox="0 0 24 24"><path d="M3 21h18M5 21V7l7-4 7 4v14M9 21v-4h6v4M9 10h.01M15 10h.01M9 14h.01M15 14h.01"/></svg></span>
<div><strong>An organisation</strong><span class="muted">Its repositories, private ones too. You need to be one of its owners.</span><br><input type="text" name="org" placeholder="its name, from github.com/NAME" aria-label="Organisation name" required></div>
<button type="submit"{{if .Known}} class="secondary"{{end}} data-busy="Connecting…">Connect organisation</button></form>
<form method="post" action="/connect/github/start" class="actrow"><input type="hidden" name="where" value="personal"><input type="hidden" name="back" value="{{.Next}}"><span class="picon"><svg viewBox="0 0 24 24"><circle cx="12" cy="8" r="4"/><path d="M4 21c0-4 4-6 8-6s8 2 8 6"/></svg></span>
<div><strong>My personal account</strong><span class="muted">Repositories you own yourself.</span></div>
<button type="submit" class="secondary" data-busy="Connecting…">Connect my personal account</button></form></div>
<div class="actnote">Sign in with GitHub: GitHub asks you to confirm, then which repositories to allow (private ones included), and brings you back here signed in.</div>
{{else if not .SignedIn}}<div class="actrows"><div class="actrow"><span class="picon gh">{{template "ghicon"}}</span><div><strong>Sign in with GitHub</strong><span class="muted">To scan your repositories and accept fixes. You only see repositories you can open on GitHub yourself.</span></div>
<a class="btn" href="/auth/github/login?next={{.Next}}" data-busy="Signing in with GitHub…">Sign in with GitHub</a></div></div>
{{if .CanManage}}<div class="ghfoot"><span class="muted">This console uses the GitHub App of <strong>{{.Owner}}</strong> ({{if .Personal}}personal account{{else}}organisation{{end}}).</span>
<form method="post" action="/connect/github/disconnect" class="inline"><input type="hidden" name="back" value="{{.Next}}"><button type="submit" class="secondary compact" data-busy="Disconnecting…">Disconnect</button></form></div>{{end}}
{{else}}<div class="ghrow"><span class="ghstep ok">1</span><div>Signed in as <strong>{{.User}}</strong>{{if .Admin}} (admin){{end}}.</div></div>
<div class="ghrow"><span class="ghstep {{if .Repos}}ok{{end}}">2</span><div>{{with .Repos}}<strong>{{len .}} repositor{{if eq (len .) 1}}y{{else}}ies{{end}}</strong>{{if $.Private}} ({{$.Private}} private){{end}} available: {{range $i, $r := .}}{{if lt $i 6}}{{if $i}}, {{end}}<span class="code">{{$r.FullName}}</span>{{end}}{{end}}{{if gt (len .) 6}} and {{sub (len .) 6}} more{{end}}.{{else}}<strong>No repositories yet.</strong> Add the ones you want to scan; private ones too.{{end}}</div>
<a class="btn {{if .Repos}}secondary{{end}}" href="{{.InstallURL}}" data-github-install data-busy="Opening GitHub…">Add or remove repositories</a></div>
<div class="ghfoot"><span class="muted">Connected to <strong>{{.Owner}}</strong> ({{if .Personal}}personal account{{else}}organisation{{end}}).{{if not .CanManage}} An admin can change this.{{end}}</span>
{{if .CanManage}}<form method="post" action="/connect/github/disconnect" class="inline"><input type="hidden" name="back" value="{{.Next}}"><button type="submit" class="secondary compact" data-busy="Disconnecting…">Disconnect</button></form>{{end}}</div>{{end}}
</div>{{end}}`
