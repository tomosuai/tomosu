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
	"net/url"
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
	s.sess.save()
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
const ghStatusHTML = `{{define "ghstatus"}}<div class="card ghstatus" id="github" data-ghstatus>
{{if not .Connected}}<details class="ghconnect"{{if .Open}} open{{end}}><summary class="btn">Sign in with GitHub</summary>
<div class="ghchoose">{{with .Known}}<div class="ghknown"><div class="muted">Connected here before; continue with it (nothing new is created on GitHub):</div>
{{range .}}<form method="post" action="/connect/github/start"><input type="hidden" name="app" value="{{.ID}}"><input type="hidden" name="back" value="{{$.Next}}"><button type="submit" data-busy="Connecting {{.Owner}}…">Continue with {{.Owner}}</button> <span class="muted">{{if .Personal}}personal account{{else}}organisation{{end}}</span></form>{{end}}
<div class="muted" style="margin-top:6px">Or connect another account:</div></div>{{end}}
<div class="ghchoices">
<form method="post" action="/connect/github/start" class="ghchoice"><input type="hidden" name="where" value="org"><input type="hidden" name="back" value="{{.Next}}"><strong>An organisation</strong>
<input type="text" name="org" placeholder="its name, from github.com/NAME" aria-label="Organisation name" required><button type="submit" data-busy="Connecting…">Connect organisation</button></form>
<form method="post" action="/connect/github/start" class="ghchoice"><input type="hidden" name="where" value="personal"><input type="hidden" name="back" value="{{.Next}}"><strong>My personal account</strong>
<span class="muted">Repositories you own yourself.</span><button type="submit" class="secondary" data-busy="Connecting…">Connect my personal account</button></form></div>
<div class="muted" style="margin-top:8px">GitHub asks you to confirm, then which repositories to allow (private ones included), and brings you back here signed in. For an organisation you need to be one of its owners.</div></div></details>
{{else if not .SignedIn}}<div class="ghrow"><div><strong>Sign in with GitHub</strong> to scan your repositories and accept fixes. You only see repositories you can open on GitHub yourself.</div>
<a class="btn" href="/auth/github/login?next={{.Next}}" data-busy="Signing in with GitHub…">Sign in with GitHub</a></div>
{{if .CanManage}}<div class="ghfoot"><span class="muted">This console uses the GitHub App of <strong>{{.Owner}}</strong> ({{if .Personal}}personal account{{else}}organisation{{end}}).</span>
<form method="post" action="/connect/github/disconnect" class="inline"><input type="hidden" name="back" value="{{.Next}}"><button type="submit" class="secondary compact" data-busy="Disconnecting…">Disconnect</button></form></div>{{end}}
{{else}}<div class="ghrow"><span class="ghstep ok">1</span><div>Signed in as <strong>{{.User}}</strong>{{if .Admin}} (admin){{end}}.</div></div>
<div class="ghrow"><span class="ghstep {{if .Repos}}ok{{end}}">2</span><div>{{with .Repos}}<strong>{{len .}} repositor{{if eq (len .) 1}}y{{else}}ies{{end}}</strong>{{if $.Private}} ({{$.Private}} private){{end}} available: {{range $i, $r := .}}{{if lt $i 6}}{{if $i}}, {{end}}<span class="code">{{$r.FullName}}</span>{{end}}{{end}}{{if gt (len .) 6}} and {{sub (len .) 6}} more{{end}}.{{else}}<strong>No repositories yet.</strong> Add the ones you want to scan; private ones too.{{end}}</div>
<a class="btn {{if .Repos}}secondary{{end}}" href="{{.InstallURL}}" data-github-install data-busy="Opening GitHub…">Add or remove repositories</a></div>
<div class="ghfoot"><span class="muted">Connected to <strong>{{.Owner}}</strong> ({{if .Personal}}personal account{{else}}organisation{{end}}).{{if not .CanManage}} An admin can change this.{{end}}</span>
{{if .CanManage}}<form method="post" action="/connect/github/disconnect" class="inline"><input type="hidden" name="back" value="{{.Next}}"><button type="submit" class="secondary compact" data-busy="Disconnecting…">Disconnect</button></form>{{end}}</div>{{end}}
</div>{{end}}`
