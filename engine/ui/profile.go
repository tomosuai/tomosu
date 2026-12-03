// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// The profile page says who you are here and which plan you are on. There
// are two separate sign-ins and the page keeps them apart:
//
//   - the Tomosu account: signing up on Tomosu cloud with Google or GitHub.
//     That account carries the plan (taken from the cloud's sign-in answer, which is
//     always believed over any default);
//   - this engine: the GitHub (or GitLab, Bitbucket) sign-in through the
//     customer's own app, or a browser unlocked with a key. It says who you
//     are on this engine and what you may change here; on its own it is the
//     Community plan.

type profileRepo struct {
	Name         string
	Admin, Write bool
}

func (s *server) profileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /profile", s.profilePage)
	mux.HandleFunc("GET /api/profile", s.apiProfile)
}

func (s *server) profileData(r *http.Request) map[string]any {
	data := map[string]any{"Product": brand.DisplayName, "Plan": cloudclient.PlanCommunity, "Cloud": s.cfg.PRI != nil}
	if s.cfg.PRI != nil {
		st := s.cfg.PRI.Status()
		data["St"] = st
		if st.SignedIn {
			data["Plan"] = st.Plan
		}
		data["Open"] = st.Open
	}
	if se := s.session(r); se != nil {
		local := map[string]any{"Admin": s.isAdmin(se)}
		switch {
		case se.key:
			local["Kind"], local["Who"] = "key", sessionActor(se)
		case se.host != "":
			local["Kind"], local["Who"], local["Host"] = "host", sessionActor(se), hostName(se.host)
		default:
			local["Kind"], local["Who"], local["Host"] = "github", se.user.Login, "GitHub"
			if se.user.Name != "" {
				local["Name"] = se.user.Name
			}
		}
		var repos []profileRepo
		for _, rp := range se.repoMap() {
			repos = append(repos, profileRepo{Name: rp.FullName, Admin: rp.Admin, Write: rp.Push || rp.Admin})
		}
		sort.Slice(repos, func(i, j int) bool { return strings.ToLower(repos[i].Name) < strings.ToLower(repos[j].Name) })
		local["Repos"] = repos
		data["Local"] = local
	}
	return data
}

func hostName(h string) string {
	switch h {
	case "gitlab":
		return "GitLab"
	case "bitbucket":
		return "Bitbucket"
	}
	return h
}

func (s *server) profilePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTmpl.ExecuteTemplate(w, "profile", s.profileData(r)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// apiProfile is the same as JSON: the plan, the Tomosu account (no token)
// and who this browser is on the engine.
func (s *server) apiProfile(w http.ResponseWriter, r *http.Request) {
	d := s.profileData(r)
	out := map[string]any{"plan": d["Plan"]}
	if st, ok := d["St"].(cloudclient.Status); ok && st.SignedIn {
		out["tomosu_account"] = map[string]any{"email": st.Email, "provider": st.Provider, "signed_in_at": st.SignedInAt, "expires_at": st.ExpiresAt}
	}
	if l, ok := d["Local"].(map[string]any); ok {
		e := map[string]any{"kind": l["Kind"], "user": l["Who"], "admin": l["Admin"]}
		if h, ok := l["Host"]; ok {
			e["host"] = h
		}
		out["engine"] = e
	}
	writeJSON(w, http.StatusOK, out)
}

const profileHTML = `{{define "profile"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Profile · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "profile"}}
<div class="pagehead"><div><h1>Profile</h1><div class="sub">Who you are here and which plan you are on.</div></div><span class="planbadge plan-{{.Plan}}">{{if eq .Plan "pro"}}Pro{{else}}Community{{end}}</span></div>
<div class="profgrid">
<section class="card"><h2>{{product}} account</h2>
{{with .St}}{{if .SignedIn}}<table class="kv"><tr><th>Email</th><td>{{.Email}}</td></tr>
<tr><th>Signed up with</th><td>{{if eq .Provider "google"}}Google{{else if eq .Provider "github"}}GitHub{{else}}—{{end}}</td></tr>
<tr><th>Plan</th><td><span class="planbadge plan-{{.Plan}}">{{if eq .Plan "pro"}}Pro{{else}}Community{{end}}</span></td></tr>
{{if not .SignedInAt.IsZero}}<tr><th>Since</th><td>{{stamp .SignedInAt}}</td></tr>{{end}}</table>
<p class="muted">Your plan comes from this account. It unlocks <a href="/prorules">Pro rules</a> and the PRI.</p>
<form method="post" action="/pri/signout" class="inline"><button class="secondary compact" type="submit">Sign out of {{product}} cloud</button></form>
{{else}}<p>Not signed up yet. {{if .Expired}}Your earlier sign-in expired. {{end}}Sign up with Google or GitHub to get <strong>Pro</strong>: Pro rules and the PRI.</p>
<a class="btn" href="/pri?back=/profile">Sign up for Pro</a>{{end}}{{else}}<p class="muted">This engine is not linked to {{product}} cloud.</p>{{end}}
</section>
<section class="card"><h2>This engine</h2>
{{with .Local}}{{if eq .Kind "key"}}<table class="kv"><tr><th>Unlocked with</th><td>{{.Who}}</td></tr><tr><th>Can change</th><td>Everything (a key acts as an admin)</td></tr></table>
{{else}}<table class="kv"><tr><th>Signed in with</th><td>{{.Host}}</td></tr><tr><th>User</th><td>{{.Who}}{{with .Name}} ({{.}}){{end}}</td></tr>
<tr><th>Role</th><td>{{if .Admin}}Admin: settings and integrations{{else}}Member{{end}}</td></tr></table>
{{with .Repos}}<details class="seeall"><summary>Accept fixes in {{len .}} repositor{{if eq (len .) 1}}y{{else}}ies{{end}}</summary><ul class="proflist">{{range .}}<li><span class="code">{{.Name}}</span>{{if .Admin}} · admin{{else if .Write}} · can accept fixes{{else}} · read only{{end}}</li>{{end}}</ul></details>{{end}}{{end}}
<p class="muted">This sign-in uses your company's own app. It shows who you are on this engine and what you can change here. On its own it is the <strong>Community</strong> plan.</p>
{{else}}<p>Not signed in on this engine. <a href="/connect/github">Sign in</a> or <a href="/unlock?next=/profile">unlock this browser</a>.</p>{{end}}
</section>
</div>
</main></body></html>{{end}}`

const profileCSS = `.planbadge{display:inline-block;padding:3px 10px;border-radius:999px;font-size:12.5px;font-weight:700;border:1px solid var(--line);color:var(--muted);background:var(--card)}
.planbadge.plan-pro{color:#6d28d9;border-color:#c4b5fd;background:color-mix(in srgb,#8b5cf6 10%,var(--card))}
.profgrid{display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:16px}.profgrid h2{margin-top:0;font-size:17px}
table.kv{width:100%;border-collapse:collapse;margin-bottom:10px}table.kv th{width:38%;text-align:left;font-weight:500;color:var(--muted);padding:6px 0;border-bottom:1px solid var(--line)}table.kv td{padding:6px 0;border-bottom:1px solid var(--line)}
.profgrid ul.wticks{list-style:none;padding-left:0}.proflist{margin:6px 0 0;padding-left:18px;font-size:13.5px}.proflist li{margin:3px 0}
`

// cloudCtx is the short "plan, PRI, Pro rules" strip on the Agent, Memory
// and Audit pages, so each says what Tomosu cloud is doing for this engine.
type cloudCtx struct {
	Plan                 string
	Linked, Signed, Open bool
	Email                string
	LastSync             time.Time
	Scores               int
	ProActive            bool
	ProChecks            int
	ProVersion           string
	ProExpires           time.Time
	Readable             bool
}

func (s *server) cloudContext() cloudCtx {
	c := cloudCtx{Plan: cloudclient.PlanCommunity}
	if s.cfg.PRI != nil {
		st := s.cfg.PRI.Status()
		c.Linked, c.Open, c.Signed, c.Email, c.LastSync, c.Scores = true, st.Open, st.SignedIn, st.Email, st.LastSync, st.Scores
		if st.SignedIn {
			c.Plan = st.Plan
		}
	}
	if s.cfg.ProRules != nil {
		ps := s.cfg.ProRules.Status()
		c.ProActive, c.ProChecks, c.ProVersion, c.ProExpires, c.Readable = ps.Active, ps.Checks, ps.Version, ps.ExpiresAt, s.cfg.ProRules.Readable()
	}
	return c
}

const cloudStripHTML = `{{define "cloudstrip"}}<div class="cloudstrip">
<a class="cs" href="/profile"><span class="csk">Plan</span><span class="planbadge plan-{{.Plan}}">{{if eq .Plan "pro"}}Pro{{else}}Community{{end}}</span>{{if .Signed}}<span class="csv">{{.Email}}</span>{{end}}</a>
<a class="cs" href="/pri"><span class="csk">PRI</span>{{if .Signed}}<span class="csv">{{if .Scores}}{{.Scores}} scored{{else}}waiting for the first score{{end}}{{if not .LastSync.IsZero}} · updated {{stamp .LastSync}}{{end}}</span>{{else}}<span class="csv">locked: sign up to see it</span>{{end}}</a>
<a class="cs" href="/prorules"><span class="csk">Pro Rules</span><span class="csv">{{if .ProActive}}{{.ProChecks}} in use · until {{stamp .ProExpires}}{{else if eq .Plan "pro"}}on their way{{else}}not in use (Community){{end}}{{if .Readable}} · development mode{{end}}</span></a>
</div>{{end}}`

const cloudStripCSS = `.cloudstrip{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:10px;margin:12px 0 18px}
.cloudstrip .cs{display:flex;flex-direction:column;gap:4px;padding:10px 14px;border:1px solid var(--line);border-radius:10px;background:var(--card);color:inherit;text-decoration:none}
.cloudstrip .cs:hover{border-color:var(--accent);text-decoration:none}.cloudstrip .csk{font-size:11px;font-weight:700;letter-spacing:.06em;text-transform:uppercase;color:var(--muted)}
.cloudstrip .csv{font-size:13px;color:var(--muted)}.cloudstrip .planbadge{align-self:flex-start}
`
