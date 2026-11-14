package ui

// One GitHub status box, the same on every page that needs GitHub (Scan a
// branch, Integrations, Connect GitHub): whether the app is connected and
// where it can be installed, who is signed in, and which repositories they
// can use. The repositories are re-read from GitHub while the person is
// signed in, so repositories added to the app show up without signing in
// again.

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// reposMaxAge is how long a signed-in person's repository list is used
// before it is read from GitHub again.
const reposMaxAge = 20 * time.Second

// refreshRepos re-reads the repositories this person can reach through the
// app when the list is older than maxAge (0 forces it). Errors keep the
// previous list.
func (s *server) refreshRepos(ctx context.Context, r *http.Request, se *session, maxAge time.Duration) {
	if se == nil || se.key {
		return
	}
	se.mu.Lock()
	fresh := maxAge > 0 && time.Since(se.reposAt) < maxAge
	se.mu.Unlock()
	if fresh {
		return
	}
	a := s.app()
	if a == nil {
		return
	}
	tok, _, err := s.GitHubToken(ctx, r)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	repos, err := ghapp.NewClient(a.Hosts()).Repos(ctx, tok)
	if err != nil {
		return
	}
	m := make(map[string]ghapp.Repo, len(repos))
	for _, rp := range repos {
		m[strings.ToLower(rp.FullName)] = rp
	}
	se.mu.Lock()
	se.repos, se.reposAt = m, time.Now()
	se.mu.Unlock()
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
}

// ghStatus builds the box for this request (refreshing the repositories).
func (s *server) ghStatus(r *http.Request, next string) GHStatus {
	st := GHStatus{Next: next}
	a := s.app()
	if a == nil {
		return st
	}
	if se := s.session(r); se != nil && s.isAdmin(se) {
		st.CanManage = true
	}
	st.Connected, st.Owner, st.InstallURL, st.Setting, st.Personal = true, a.Owner, "/connect/github/install", a.SettingsURL(), a.PersonalOwner()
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
const ghStatusHTML = `{{define "ghstatus"}}<div class="card ghstatus" data-ghstatus>
{{if not .Connected}}<div><strong>Not connected.</strong> Connect GitHub once to let people sign in with GitHub, scan any branch and open fix pull requests as themselves.</div>
<div style="margin-top:10px"><a class="btn" href="/connect/github">Connect GitHub</a></div>
{{else}}<div class="ghrow"><span class="ghstep {{if .SignedIn}}ok{{end}}">1</span><div>{{if .SignedIn}}Signed in as <strong>{{.User}}</strong>{{if .Admin}} (admin){{end}}.{{else}}<strong>Sign in with GitHub</strong> to scan and fix: you only see repositories you can open on GitHub.{{end}}</div>
{{if not .SignedIn}}<a class="btn" href="/auth/github/login?next={{.Next}}">Sign in with GitHub</a>{{end}}</div>
<div class="ghrow"><span class="ghstep {{if .Repos}}ok{{end}}">2</span><div>{{if .SignedIn}}{{with .Repos}}<strong>{{len .}} repositor{{if eq (len .) 1}}y{{else}}ies{{end}}</strong>{{if $.Private}} ({{$.Private}} private){{end}} available: {{range $i, $r := .}}{{if lt $i 6}}{{if $i}}, {{end}}<span class="code">{{$r.FullName}}</span>{{end}}{{end}}{{if gt (len .) 6}} and {{sub (len .) 6}} more{{end}}.{{else}}<strong>No repositories yet.</strong> Add the ones you want to scan; private ones too.{{end}}{{else}}Repositories: the app can be installed on <strong>{{.Owner}}</strong>'s repositories.{{end}}</div>
<a class="btn {{if .Repos}}secondary{{end}}" href="{{.InstallURL}}" target="_blank" rel="noopener" data-github-install>Add or remove repositories ↗</a></div>
{{if .Personal}}<div class="banner" style="margin:10px 0 0">This app belongs to your personal account <strong>{{.Owner}}</strong>, which is a fine place for it: <strong>{{.Owner}}</strong>'s repositories can be scanned, private ones included. GitHub only lets an app be installed on the account it was created in, so repositories owned by an <em>organisation</em> are not offered here. If you need one of those, <a href="/connect/github?move=1">move the app to that organisation</a>.</div>{{end}}
<div class="muted" style="margin-top:8px">GitHub opens in a new tab. Choose <strong>All repositories</strong> (recommended; private ones included) or pick some, then <strong>Install &amp; Authorize</strong>. Come back to this tab: it updates by itself, and you are signed in.</div>
{{if .CanManage}}<details class="ghmanage" style="margin-top:12px"><summary>Change account or disconnect</summary>
<p class="muted">The app is connected to <strong>{{.Owner}}</strong>{{if .Personal}} (a personal account){{else}} (an organisation){{end}}. GitHub cannot move an app between accounts, so changing it means connecting a new app; this browser stays able to make changes in between. Afterwards, delete the old app in <a href="{{.Setting}}" target="_blank" rel="noopener">its settings on GitHub</a> (Advanced → Delete GitHub App).</p>
<div style="display:flex;gap:8px;flex-wrap:wrap">
<form method="post" action="/connect/github/disconnect"><input type="hidden" name="where" value="org"><button type="submit">Reconnect to an organisation</button></form>
<form method="post" action="/connect/github/disconnect"><input type="hidden" name="where" value="personal"><button class="secondary" type="submit">Reconnect to my personal account</button></form>
<form method="post" action="/connect/github/disconnect"><button class="secondary" type="submit">Disconnect only</button></form></div>
<p class="muted" style="margin-top:8px">Disconnecting signs everyone out of GitHub here and stops fix pull requests until an app is connected again. Findings, scans and settings are kept.</p></details>{{end}}{{end}}
</div>{{end}}`
