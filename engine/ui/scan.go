// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Pre-Merge (scan a branch): pick a repository the GitHub App can reach and one of its
// branches; the engine downloads that branch into a temporary folder on its
// own machine, runs the checks, deletes the code and lists the findings
// with the others, labelled with the branch.

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// BranchScanner scans branches through the customer's GitHub App.
type BranchScanner interface {
	Branches(ctx context.Context, token, repo string) ([]ghscan.Branch, string, error)
	// Start begins a scan and returns at once; the work carries on in the
	// background, so leaving the page does not kill it.
	Start(token, repo, branch, by string, assist bool) error
	// StartWith is Start with every option, such as a public repository
	// read without the app.
	StartWith(q ScanStart) error
	// Running lists the scans going on now.
	Running() []ghscan.Running
	// AssistAvailable reports whether a model is configured, so the page
	// offers model assist only when asking for it would do something.
	AssistAvailable() bool
	// ModelName is the provider and model the box would use, named on the
	// page so nobody has to guess which model answered.
	ModelName() string
	Scans() []ghscan.Scan
	// Remove forgets one scan by its id.
	Remove(id string) error
}

// ScanRemover is a Branches that removes a branch or a whole repository from
// the app: every kept scan of it, and what the app kept about their findings
// (decisions, Tomosu Agent memory, fix pull request records and, when no
// branch of the repository is left, its PRI history). The audit log keeps a
// record of the removal; pull requests already open stay open on the code
// host. branch "" means every branch of the repository.
type ScanRemover interface {
	RemoveScans(ctx context.Context, repo, branch, host, by string) (ScanRemoval, error)
}

// ScanRemoval is what removing a branch or repository cleared.
type ScanRemoval struct {
	Scans     int // kept scans removed
	Decisions int // findings whose Accept or Reject was forgotten
	Memory    int // Tomosu Agent memory entries deleted
	// OpenPulls are fix pull requests still open on the code host, which the
	// app no longer tracks (their addresses).
	OpenPulls []string
	// PRI is true when the repository's PRI history was cleared.
	PRI bool
}

// Message says what was removed, in words.
func (r ScanRemoval) Message(what string) string {
	msg := fmt.Sprintf("Removed %s: %d scan%s", what, r.Scans, plural(r.Scans))
	if r.Decisions > 0 {
		msg += fmt.Sprintf(", %d decision%s", r.Decisions, plural(r.Decisions))
	}
	if r.Memory > 0 {
		msg += fmt.Sprintf(", %d Tomosu Agent memory entr%s", r.Memory, map[bool]string{true: "y", false: "ies"}[r.Memory == 1])
	}
	if r.PRI {
		msg += " and its PRI history"
	}
	msg += "."
	if n := len(r.OpenPulls); n > 0 {
		msg += fmt.Sprintf(" %d fix pull request%s still open on the code host; close %s there if you no longer want %s: %s",
			n, plural(n), map[bool]string{true: "it", false: "them"}[n == 1], map[bool]string{true: "it", false: "them"}[n == 1], strings.Join(r.OpenPulls, ", "))
	}
	return msg
}

// ScanStart is one scan to start.
type ScanStart struct {
	Token, Repo, Branch, By string
	Assist                  bool
	// Hosts, when set, is the GitHub to download from (public repositories
	// are read without the app); otherwise the app's.
	Hosts      *ghapp.Hosts
	Visibility string
	// Source and Host read the repository from GitLab or Bitbucket, as the
	// signed-in person, instead of GitHub.
	Source ghscan.Source
	Host   string
}

func (s *server) scanRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /scan", s.scanPage)
	mux.HandleFunc("POST /scan", s.scanPost)
	mux.HandleFunc("POST /scan/forget", s.scanForget)
	mux.HandleFunc("GET /api/scans", s.apiScans)
	mux.HandleFunc("GET /scan/report", s.scanReport)
	mux.HandleFunc("GET /scan/findings", s.scanView)
}

type scanRow struct {
	ghscan.Scan
	Critical, High, Low int
	// Latest is true for the newest scan of its branch, the one whose
	// findings are on the Findings page; older rows are history.
	Latest bool
	// Routes counts the scan's findings by how each was produced, in the
	// fixed order, so the table says what the scan actually yielded.
	Routes []routeCount
	// Branches is how many branches of this repository the app keeps, so
	// Remove can offer the whole repository.
	Branches int
}

func scanRows(sc []ghscan.Scan) []scanRow {
	out := make([]scanRow, 0, len(sc))
	seen := map[string]bool{}
	branches := map[string]map[string]bool{}
	for _, x := range sc {
		k := strings.ToLower(x.Repo) + "\x00" + x.Host
		if branches[k] == nil {
			branches[k] = map[string]bool{}
		}
		branches[k][x.Branch] = true
	}
	for _, x := range sc {
		r := scanRow{Scan: x, Latest: !seen[x.Key()], Branches: len(branches[strings.ToLower(x.Repo)+"\x00"+x.Host])}
		seen[x.Key()] = true
		r.Routes = routeCounts(finding.RouteCounts(x.Findings))
		for _, f := range x.Findings {
			switch finding.SeverityOf(f) {
			case finding.SeverityCritical:
				r.Critical++
			case finding.SeverityHigh:
				r.High++
			default:
				r.Low++
			}
		}
		r.Findings = nil // the page lists counts; the findings are on Findings
		r.Architecture = nil
		out = append(out, r)
	}
	return out
}

func (s *server) scanPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	data := map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName, "GitHubOn": s.app() != nil, "Owner": func() string {
		if a := s.app(); a != nil {
			return a.Owner
		}
		return ""
	}(), "On": s.cfg.Branches != nil,
		"Repo": q.Get("repo"), "Branch": q.Get("branch"), "Done": q.Get("done"), "Problem": q.Get("problem")}
	if s.cfg.Branches != nil {
		data["Assist"] = s.cfg.Branches.AssistAvailable()
		if s.cfg.Console != nil {
			data["AgentOn"] = s.settingValue("llm.enabled") == "true"
		}
		data["Running"] = s.visibleRunning(r.Context())
		data["Model"] = s.cfg.Branches.ModelName()
	}
	// GitHub's own box lives on Connect; refresh the repositories here so
	// ones just added on GitHub show up.
	if se := s.githubSession(r); se != nil {
		s.refreshRepos(r.Context(), r, se, reposMaxAge)
	}
	if se := s.forgeSession(r); se != nil && s.cfg.Branches != nil {
		s.refreshForgeRepos(r.Context(), r, se, reposMaxAge)
	}
	// After the refresh, since it decides which scans this person sees.
	if s.cfg.Branches != nil {
		rows := s.visibleScanRows(r.Context())
		pg := paginate(q, "page", len(rows), 10)
		data["Scans"], data["Pager"] = pageOf(rows, pg), pg
	}
	if pub := strings.TrimSpace(q.Get("public")); pub != "" && s.cfg.Branches != nil {
		data["Public"] = pub
		if info, err := s.publicRepo(r.Context(), pub); err != nil {
			data["PublicProblem"] = err.Error()
		} else {
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			bs, def, err := ghscan.Branches(ctx, s.publicHosts(), "", info.FullName)
			cancel()
			if err != nil {
				data["PublicProblem"] = "Could not list the branches: " + err.Error()
			}
			data["Public"], data["PublicBranches"], data["PublicDefault"] = info.FullName, bs, def
		}
	}
	if se := s.forgeSession(r); se != nil && s.cfg.Branches != nil {
		data["User"], data["HostTitle"], data["Host"] = se.user.Login, forge.Title(se.host), se.host
		var repos []string
		for _, rp := range se.repoMap() {
			repos = append(repos, rp.FullName)
		}
		sort.Strings(repos)
		data["Repos"] = repos
		if repo := q.Get("repo"); repo != "" {
			if _, ok := se.repoMap()[strings.ToLower(repo)]; !ok {
				data["Problem"] = "You cannot reach " + repo + " with your " + forge.Title(se.host) + " sign-in"
			} else if tok, err := s.forgeToken(r.Context(), r, se); err != nil {
				data["Problem"] = err.Error()
			} else {
				ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
				bs, def, err := forge.New(s.forgeApp(se.host)).Branches(ctx, tok, repo)
				cancel()
				if err != nil {
					data["Problem"] = "Could not list the branches: " + err.Error()
				}
				data["BranchList"], data["Default"] = bs, def
			}
		}
	}
	var logins []forgeStatus
	for _, st := range s.forgeStatuses(r, "/scan") {
		if st.App != nil && !st.SignedIn {
			logins = append(logins, st)
		}
	}
	data["ForgeLogins"] = logins
	if se := s.githubSession(r); se != nil && s.cfg.Branches != nil {
		data["User"] = se.user.Login
		var repos []string
		for _, rp := range se.repoMap() {
			repos = append(repos, rp.FullName)
		}
		sort.Strings(repos)
		data["Repos"] = repos
		if repo := q.Get("repo"); repo != "" {
			if _, ok := se.repoMap()[strings.ToLower(repo)]; !ok {
				data["Problem"] = "You cannot reach " + repo + " through the GitHub App (is it installed on it?)"
			} else if tok, _, err := s.GitHubToken(r.Context(), r); err != nil {
				data["Problem"] = err.Error()
			} else {
				ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
				bs, def, err := s.cfg.Branches.Branches(ctx, tok, repo)
				cancel()
				if err != nil {
					data["Problem"] = "Could not list the branches: " + err.Error()
				}
				data["BranchList"], data["Default"] = bs, def
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = scanTmpl.ExecuteTemplate(w, "scan", data)
}

// publicHosts is the GitHub that public repositories are read from: the
// configured one (GitHub Enterprise, or a stand-in in the demo), otherwise
// github.com. No app or sign-in is needed.
func (s *server) publicHosts() ghapp.Hosts {
	if s.cfg.GitHub != nil && s.cfg.GitHub.Hosts != nil {
		return s.cfg.GitHub.Hosts()
	}
	return ghapp.DefaultHosts
}

// publicRepo checks that input names a public repository and returns its
// exact name and default branch.
func (s *server) publicRepo(ctx context.Context, input string) (ghscan.Info, error) {
	repo, err := ghscan.ParseRepo(input)
	if err != nil {
		return ghscan.Info{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	info, err := ghscan.RepoInfo(ctx, s.publicHosts(), "", repo)
	switch {
	case ghapp.IsStatus(err, 404):
		return info, fmt.Errorf("GitHub has no public repository %s. Private repositories are scanned with the GitHub App, below", repo)
	case ghapp.IsStatus(err, 403) || ghapp.IsStatus(err, 429):
		return info, errors.New("GitHub is limiting requests from this engine for now (about 60 an hour without sign-in); try again in a while")
	case err != nil:
		return info, fmt.Errorf("could not reach GitHub: %v", err)
	case info.Private:
		return info, fmt.Errorf("%s is private: scan it with the GitHub App, below", repo)
	}
	return info, nil
}

// scanPublic starts a scan of a public repository: no app, no sign-in.
// scanAssist says a scan uses Tomosu Intelligence (the agent with the
// customer's own model): always when the agent is on in Settings (there is no tick box
// any more). A caller can still ask for a
// rules-only scan with assist=0.
func (s *server) scanAssist(r *http.Request) bool {
	return s.cfg.Branches.AssistAvailable() && r.FormValue("assist") != "0" && r.FormValue("assist") != "false"
}

func (s *server) scanPublic(w http.ResponseWriter, r *http.Request, repo, branch string) {
	back := "/scan?public=" + url.QueryEscape(repo) + "#public"
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok && !strings.Contains(msg, "no write access") {
		redirectOr(w, r, back, http.StatusUnauthorized, "Unlock this browser or sign in to scan: "+msg, nil)
		return
	}
	if actor == "" {
		actor = s.actor(r)
	}
	info, err := s.publicRepo(r.Context(), repo)
	if err != nil {
		redirectOr(w, r, back, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if branch == "" {
		branch = info.DefaultBranch
	}
	h := s.publicHosts()
	// Tomosu Intelligence uses the customer's own model, so only someone
	// who may make changes here spends it on a public repository.
	assist := ok && s.scanAssist(r)
	if err := s.cfg.Branches.StartWith(ScanStart{Repo: info.FullName, Branch: branch, By: actor, Hosts: &h, Visibility: "public", Assist: assist}); err != nil {
		redirectOr(w, r, back, http.StatusConflict, "The scan did not start: "+err.Error(), nil)
		return
	}
	s.event("scan", actor, "started a scan of public "+info.FullName+" at "+branch)
	if wantsHTML(r) {
		http.Redirect(w, r, "/scan?"+url.Values{"repo": {info.FullName}, "branch": {branch}, "done": {"started"}}.Encode(), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "repo": info.FullName, "branch": branch, "visibility": "public"})
}

func (s *server) scanPost(w http.ResponseWriter, r *http.Request) {
	repo, branch := strings.TrimSpace(r.FormValue("repo")), strings.TrimSpace(r.FormValue("branch"))
	back := "/scan?repo=" + url.QueryEscape(repo)
	if s.cfg.Branches == nil {
		redirectOr(w, r, back, http.StatusNotFound, "scanning branches needs the running engine with GitHub connected", nil)
		return
	}
	if r.FormValue("public") == "1" {
		s.scanPublic(w, r, repo, branch)
		return
	}
	if fse := s.forgeSession(r); fse != nil {
		s.scanForge(w, r, fse, repo, branch, back)
		return
	}
	se := s.githubSession(r)
	if se == nil {
		redirectOr(w, r, back, http.StatusUnauthorized, "sign in with GitHub to scan a branch (the scan reads the code as you)", nil)
		return
	}
	if _, msg, ok := s.allow(r, scopeWrite, ""); !ok && !strings.Contains(msg, "no write access") {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	if _, ok := se.repoMap()[strings.ToLower(repo)]; !ok {
		s.refreshRepos(r.Context(), r, se, 0) // added on GitHub just now?
	}
	if _, ok := se.repoMap()[strings.ToLower(repo)]; !ok {
		redirectOr(w, r, back, http.StatusForbidden, "you cannot reach "+repo+" through the GitHub App", nil)
		return
	}
	tok, user, err := s.GitHubToken(r.Context(), r)
	if err != nil {
		redirectOr(w, r, back, http.StatusUnauthorized, err.Error(), nil)
		return
	}
	if branch == "" {
		// Scanned straight from the repository list: its default branch.
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		_, def, err := s.cfg.Branches.Branches(ctx, tok, repo)
		cancel()
		if err != nil || def == "" {
			redirectOr(w, r, back, http.StatusBadGateway, "Could not find the default branch of "+repo+"; choose a branch.", nil)
			return
		}
		branch = def
	}
	assist := s.scanAssist(r)
	vis := "public"
	if rp := se.repoMap()[strings.ToLower(repo)]; rp.Private {
		vis = "private"
	}
	if err := s.cfg.Branches.StartWith(ScanStart{Token: tok, Repo: repo, Branch: branch, By: user.Login, Assist: assist, Visibility: vis}); err != nil {
		redirectOr(w, r, back, http.StatusConflict, "The scan did not start: "+err.Error(), nil)
		return
	}
	s.event("scan", user.Login, "started a scan of "+repo+" at "+branch)
	if wantsHTML(r) {
		http.Redirect(w, r, "/scan?"+url.Values{"repo": {repo}, "branch": {branch}, "done": {"started"}}.Encode(), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "repo": repo, "branch": branch, "assist": assist})
}

// scanForge scans a GitLab or Bitbucket branch as the signed-in person.
func (s *server) scanForge(w http.ResponseWriter, r *http.Request, se *session, repo, branch, back string) {
	title := forge.Title(se.host)
	if _, msg, ok := s.allow(r, scopeWrite, ""); !ok && !strings.Contains(msg, "no write access") {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	if _, ok := se.repoMap()[strings.ToLower(repo)]; !ok {
		s.refreshForgeRepos(r.Context(), r, se, 0)
	}
	rp, ok := se.repoMap()[strings.ToLower(repo)]
	if !ok {
		redirectOr(w, r, back, http.StatusForbidden, "you cannot reach "+repo+" with your "+title+" sign-in", nil)
		return
	}
	tok, err := s.forgeToken(r.Context(), r, se)
	if err != nil {
		redirectOr(w, r, back, http.StatusUnauthorized, err.Error(), nil)
		return
	}
	cl := forge.New(s.forgeApp(se.host))
	if branch == "" {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		_, def, err := cl.Branches(ctx, tok, rp.FullName)
		cancel()
		if err != nil || def == "" {
			redirectOr(w, r, back, http.StatusBadGateway, "Could not find the default branch of "+repo+"; choose a branch.", nil)
			return
		}
		branch = def
	}
	assist := s.scanAssist(r)
	vis := "public"
	if rp.Private {
		vis = "private"
	}
	if err := s.cfg.Branches.StartWith(ScanStart{Repo: rp.FullName, Branch: branch, By: se.user.Login, Assist: assist, Visibility: vis, Source: cl.Source(tok), Host: se.host}); err != nil {
		redirectOr(w, r, back, http.StatusConflict, "The scan did not start: "+err.Error(), nil)
		return
	}
	s.event("scan", se.user.Login, "started a scan of "+rp.FullName+" ("+title+") at "+branch)
	if wantsHTML(r) {
		http.Redirect(w, r, "/scan?"+url.Values{"repo": {rp.FullName}, "branch": {branch}, "done": {"started"}}.Encode(), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "repo": rp.FullName, "branch": branch, "assist": assist, "host": se.host})
}

func (s *server) scanForget(w http.ResponseWriter, r *http.Request) {
	if _, msg, ok := s.allow(r, scopeWrite, ""); !ok {
		redirectOr(w, r, "/scan", http.StatusUnauthorized, msg, nil)
		return
	}
	repo, branch, host, id := r.FormValue("repo"), r.FormValue("branch"), r.FormValue("host"), r.FormValue("id")
	// scope: "scan" removes one earlier scan (its findings were never the
	// branch's current ones); "branch" removes the branch from the app;
	// "repo" removes every branch of the repository. Older links send an id
	// and no scope: that one scan.
	scope := r.FormValue("scope")
	if scope == "" {
		scope = map[bool]string{true: "scan", false: "branch"}[id != ""]
	}
	if s.cfg.Branches == nil {
		redirectOr(w, r, "/scan", http.StatusOK, "Nothing to remove.", nil)
		return
	}
	if scope == "scan" {
		_ = s.cfg.Branches.Remove(id)
		redirectOr(w, r, "/scan", http.StatusOK, "Removed an earlier scan of "+repo+" at "+branch+".", nil)
		return
	}
	what := repo + " at " + branch
	if scope == "repo" {
		branch, what = "", repo+" (every branch)"
	}
	if rm, ok := s.cfg.Branches.(ScanRemover); ok {
		res, err := rm.RemoveScans(r.Context(), repo, branch, host, s.actor(r))
		if err != nil {
			redirectOr(w, r, "/scan", http.StatusInternalServerError, "Could not remove "+what+": "+err.Error(), nil)
			return
		}
		redirectOr(w, r, "/scan", http.StatusOK, res.Message(what), nil)
		return
	}
	n := 0
	for _, x := range s.cfg.Branches.Scans() {
		if strings.EqualFold(x.Repo, repo) && x.Host == host && (branch == "" || x.Branch == branch) && s.cfg.Branches.Remove(x.ID) == nil {
			n++
		}
	}
	redirectOr(w, r, "/scan", http.StatusOK, ScanRemoval{Scans: n}.Message(what), nil)
}

func (s *server) apiScans(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Branches == nil {
		writeJSON(w, http.StatusOK, map[string]any{"scans": []any{}, "running": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scans": s.visibleScanRows(r.Context()), "running": s.visibleRunning(r.Context())})
}

var scanTmpl = template.Must(template.Must(pageTmpl.Clone()).Funcs(template.FuncMap{
	"stamp": func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
}).Parse(`{{define "scanfields"}}<input type="hidden" name="format" value="html"><input type="hidden" name="id" value="{{.ID}}"><input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="branch" value="{{.Branch}}"><input type="hidden" name="host" value="{{.Host}}">{{end}}
{{define "xicon"}}<svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg>{{end}}
{{define "scanremove"}}{{if not .Latest}}<form method="post" action="/scan/forget" data-confirm="Remove this earlier scan of {{.Repo}} at {{.Branch}}? The branch's current findings are not affected.">{{template "scanfields" .}}<input type="hidden" name="scope" value="scan"><button class="ib no" type="submit" title="Remove this earlier scan" aria-label="Remove">{{template "xicon"}}</button></form>
{{else if gt .Branches 1}}<details class="pop"><summary class="ib no" title="Remove from {{product}}" aria-label="Remove">{{template "xicon"}}</summary><div class="menu"><div class="h">Remove from {{product}}…</div>
<form method="post" action="/scan/forget" data-confirm="Remove {{.Branch}} of {{.Repo}} from {{product}}? Its scans, findings, decisions and {{product}} Agent memory are deleted. Fix pull requests already opened stay open on the code host. The audit log keeps a record of the removal.">{{template "scanfields" .}}<input type="hidden" name="scope" value="branch"><button type="submit">This branch ({{.Branch}})</button></form>
<form method="post" action="/scan/forget" data-confirm="Remove {{.Repo}} and all {{.Branches}} of its branches from {{product}}? Every scan, finding, decision, {{product}} Agent memory entry and its PRI history are deleted. Fix pull requests already opened stay open on the code host. The audit log keeps a record of the removal.">{{template "scanfields" .}}<input type="hidden" name="scope" value="repo"><button type="submit">The whole repository ({{.Branches}} branches)</button></form></div></details>
{{else}}<form method="post" action="/scan/forget" data-confirm="Remove {{.Repo}} from {{product}}? Its scans, findings, decisions, {{product}} Agent memory and PRI history are deleted. Fix pull requests already opened stay open on the code host. The audit log keeps a record of the removal.">{{template "scanfields" .}}<input type="hidden" name="scope" value="repo"><button class="ib no" type="submit" title="Remove {{.Repo}} from {{product}}" aria-label="Remove">{{template "xicon"}}</button></form>{{end}}{{end}}
{{define "scan"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Pre-Merge · {{.Product}}</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "scan"}}
<div class="pagehead"><div><h1>Pre-Merge</h1><div class="sub">Check any branch before it merges. Code is checked on this machine and deleted; only findings are kept.</div></div></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{if eq .Done "started"}}<div class="banner good"><strong>Scanning {{.Repo}}{{with .Branch}} at {{.}}{{end}}.</strong> Progress shows at the bottom right.</div>
{{else}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}{{end}}
{{if .On}}{{template "intelteaser" .}}{{end}}
<h2 id="mine">Scan a branch of your repositories</h2>
{{if and .User .Repos}}<div class="card"><form id="scanform" method="post" action="/scan" class="scanform" data-scan-form><input type="hidden" name="format" value="html">
<div class="grid2" style="align-items:end"><label>Repository<select name="repo" required data-reload-repo><option value="">Choose…</option>{{range .Repos}}<option{{if eq . $.Repo}} selected{{end}}>{{.}}</option>{{end}}</select></label>
<label>Branch<select name="branch">{{with .BranchList}}{{range .}}<option value="{{.Name}}"{{if eq .Name $.Default}} selected{{end}}>{{.Name}}{{if eq .Name $.Default}} (default){{end}}{{if .Protected}} · protected{{end}}</option>{{end}}{{else}}<option value="">Default branch</option>{{end}}</select></label></div>
<button type="submit">Scan this branch</button></form>
<div class="muted" style="margin-top:8px">Signed in{{with .HostTitle}} with {{.}}{{end}} as <strong>{{.User}}</strong> · {{len .Repos}} repositor{{if eq (len .Repos) 1}}y{{else}}ies{{end}}. {{if .HostTitle}}You see the repositories you are a member of on {{.HostTitle}}.{{else}}Missing one? Add it on <a href="/integrations?next=/scan#github">Connect</a>.{{end}}</div></div>
{{else}}<div class="card" style="display:flex;gap:16px;align-items:center;justify-content:space-between;flex-wrap:wrap">{{if .User}}<div><strong>No repositories yet.</strong> Choose which of your repositories {{.Product}} may read, private ones too.</div>
<a class="btn" href="/connect/github/install?back=/scan" data-busy="Opening GitHub…">Add repositories</a>
{{else if .GitHubOn}}<div>GitHub is connected ({{.Owner}}). One click shows your repositories here.</div>
<a class="btn" href="/auth/github/login?next=/scan" data-busy="Getting your repositories…">Show my repositories</a>
{{else}}<div>Scan your own or your organisation's repositories, private ones included: connect GitHub once (or GitLab or Bitbucket, also on Connect).</div>
<a class="btn" href="/integrations?next=/scan#github">Connect GitHub</a>{{end}}{{range .ForgeLogins}}<a class="btn secondary" href="/auth/{{.Host}}/login?next=/scan" data-busy="Signing in with {{.Title}}…">Sign in with {{.Title}}</a>{{end}}</div>{{end}}
<h2 id="scanned">Scanned branches</h2>
<div class="card table" id="scanned-list"><table class="mt"><tr><th>Repository</th><th>Branch</th><th>Scanned</th><th class="num">Files</th><th>Findings</th><th>{{product}} Agent</th><th>Report</th><th></th></tr>
{{range .Scans}}<tr><td><div class="cell2"><span class="strong">{{.Repo}}</span><span class="sub">{{if eq .Visibility "public"}}Public{{else if eq .Visibility "private"}}Private{{else}}—{{end}}{{if eq .Host "gitlab"}} · GitLab{{else if eq .Host "bitbucket"}} · Bitbucket{{end}}</span></div></td><td><div class="cell2"><span class="code">{{.Branch}}</span><span class="sub code">{{printf "%.7s" .Commit}}</span></div></td><td><div class="cell2"><span class="nowrap">{{stamp .At}}</span><span class="sub">{{with .By}}by {{.}}{{end}}</span></div></td><td class="num">{{.Files}}</td>
<td><a href="{{if .Latest}}/findings?repo={{.Repo}}&branch={{.Branch}}{{else}}/scan/findings?id={{.ID}}{{end}}"><span class="sev critical">{{.Critical}}</span> <span class="sev high">{{.High}}</span> <span class="sev low">{{.Low}}</span></a>{{if not .Latest}}<div class="sub" title="A newer scan of this branch holds its findings on the Findings page">earlier scan</div>{{end}}</td>
<td class="modelcell">{{with .Model}}<span title="{{agentline .}}">{{agentshort .}}</span>{{else}}<span class="muted">rules only</span>{{end}}
{{$row := .}}{{with .Routes}}<div class="routes">{{range .}}<a class="tag route {{.Key}}" href="/findings?repo={{$row.Repo}}&branch={{$row.Branch}}&how={{.Key}}">{{.Name}} {{.N}}</a>{{end}}</div>{{end}}</td>
<td><a class="rbtn" href="/scan/report?id={{.ID}}" target="_blank" rel="noopener" title="Open the PDF report of {{.Repo}} at {{.Branch}}; download it from the viewer"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 3h7l5 5v13H7zM14 3v5h5M10 13h6M10 17h6"/></svg>Report</a></td>
<td><div class="icons"><a class="btn secondary compact" href="{{if .Latest}}/findings?repo={{.Repo}}&branch={{.Branch}}{{else}}/scan/findings?id={{.ID}}{{end}}" title="{{if .Latest}}View the findings of {{.Repo}} at {{.Branch}}{{else}}An earlier scan: what it found (read-only). Report opens the PDF{{end}}">View</a><form method="post" action="/scan" data-scan-form><input type="hidden" name="format" value="html">{{if eq .Visibility "public"}}<input type="hidden" name="public" value="1">{{end}}<input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="branch" value="{{.Branch}}"><button class="ib" type="submit" title="{{if $.Assist}}Scan again, with {{product}} Intelligence{{else}}Scan again, rules only{{end}}" aria-label="Scan again"><svg viewBox="0 0 24 24"><path d="M20 12a8 8 0 1 1-2.3-5.7M20 4v5h-5"/></svg></button></form>
{{template "scanremove" .}}</div></td></tr>
{{else}}<tr><td colspan="8" class="muted">No branch scanned yet.</td></tr>{{end}}</table></div>
<div id="scanned-pager">{{with .Pager}}{{template "pager" .}}{{end}}</div>
<h2 id="public">Scan a public repository</h2>
<div class="card">{{with .PublicProblem}}<div class="banner bad" style="margin-top:0">{{.}}</div>{{end}}
<form method="get" action="/scan#public" class="grid2" style="align-items:end"><label>Public repository (owner/name, or paste its GitHub address)<input type="text" name="public" value="{{.Public}}" placeholder="for example psf/requests" required></label><button type="submit" class="secondary">Show branches</button></form>
{{with .PublicBranches}}<form method="post" action="/scan" class="grid2" style="align-items:end;margin-top:12px" data-scan-form><input type="hidden" name="format" value="html"><input type="hidden" name="public" value="1"><input type="hidden" name="repo" value="{{$.Public}}">
<label>Branch of {{$.Public}}<select name="branch">{{range .}}<option value="{{.Name}}"{{if eq .Name $.PublicDefault}} selected{{end}}>{{.Name}}{{if eq .Name $.PublicDefault}} (default){{end}}</option>{{end}}</select></label>
<button type="submit">Scan this branch</button></form>{{end}}
<div class="muted" style="margin-top:8px">No GitHub connection needed for public repositories.</div></div>
<p class="muted">From a terminal: <span class="code">{{.Binary}} scan --github owner/name --branch feature/x</span> (add <span class="code">--public</span> for a public repository, without the app)</p>
</main></body></html>{{end}}`))
