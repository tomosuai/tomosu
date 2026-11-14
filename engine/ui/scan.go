package ui

// Scan a branch: pick a repository the GitHub App can reach and one of its
// branches; the engine downloads that branch into a temporary folder on its
// own machine, runs the checks, deletes the code and lists the findings
// with the others, labelled with the branch.

import (
	"context"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// BranchScanner scans branches through the customer's GitHub App.
type BranchScanner interface {
	Branches(ctx context.Context, token, repo string) ([]ghscan.Branch, string, error)
	// Start begins a scan and returns at once; the work carries on in the
	// background, so leaving the page does not kill it.
	Start(token, repo, branch, by string, assist bool) error
	// Running lists the scans going on now.
	Running() []ghscan.Running
	// AssistAvailable reports whether a model is configured, so the page
	// offers model assist only when asking for it would do something.
	AssistAvailable() bool
	// ModelName is the provider and model the box would use, named on the
	// page so nobody has to guess which model answered.
	ModelName() string
	Scans() []ghscan.Scan
	Remove(repo, branch string) error
}

func (s *server) scanRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /scan", s.scanPage)
	mux.HandleFunc("POST /scan", s.scanPost)
	mux.HandleFunc("POST /scan/forget", s.scanForget)
	mux.HandleFunc("GET /api/scans", s.apiScans)
}

type scanRow struct {
	ghscan.Scan
	Critical, High, Low int
	// Routes counts the scan's findings by how each was produced, in the
	// fixed order, so the table says what the scan actually yielded.
	Routes []routeCount
}

func scanRows(sc []ghscan.Scan) []scanRow {
	out := make([]scanRow, 0, len(sc))
	for _, x := range sc {
		r := scanRow{Scan: x}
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
		out = append(out, r)
	}
	return out
}

func (s *server) scanPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	data := map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName, "GitHubOn": s.app() != nil, "On": s.cfg.Branches != nil,
		"Repo": q.Get("repo"), "Branch": q.Get("branch"), "Done": q.Get("done"), "Problem": q.Get("problem")}
	if s.cfg.Branches != nil {
		data["Assist"] = s.cfg.Branches.AssistAvailable()
		data["Running"] = s.cfg.Branches.Running()
		data["Model"] = s.cfg.Branches.ModelName()
		data["AssistOn"] = q.Get("assist") == "1"
		rows := scanRows(s.cfg.Branches.Scans())
		pg := paginate(q, "page", len(rows), 15)
		data["Scans"], data["Pager"] = pageOf(rows, pg), pg
	}
	data["GH"] = s.ghStatus(r, "/scan")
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

func (s *server) scanPost(w http.ResponseWriter, r *http.Request) {
	repo, branch := strings.TrimSpace(r.FormValue("repo")), strings.TrimSpace(r.FormValue("branch"))
	back := "/scan?repo=" + url.QueryEscape(repo)
	if s.cfg.Branches == nil {
		redirectOr(w, r, back, http.StatusNotFound, "scanning branches needs the running engine with GitHub connected", nil)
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
	assist := r.FormValue("assist") != "" && s.cfg.Branches.AssistAvailable()
	if err := s.cfg.Branches.Start(tok, repo, branch, user.Login, assist); err != nil {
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

func (s *server) scanForget(w http.ResponseWriter, r *http.Request) {
	if _, msg, ok := s.allow(r, scopeWrite, ""); !ok {
		redirectOr(w, r, "/scan", http.StatusUnauthorized, msg, nil)
		return
	}
	if s.cfg.Branches != nil {
		_ = s.cfg.Branches.Remove(r.FormValue("repo"), r.FormValue("branch"))
	}
	redirectOr(w, r, "/scan", http.StatusOK, "Removed the scan of "+r.FormValue("repo")+" at "+r.FormValue("branch")+" and its findings.", nil)
}

func (s *server) apiScans(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Branches == nil {
		writeJSON(w, http.StatusOK, map[string]any{"scans": []any{}, "running": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scans": scanRows(s.cfg.Branches.Scans()), "running": s.cfg.Branches.Running()})
}

var scanTmpl = template.Must(template.Must(pageTmpl.Clone()).Funcs(template.FuncMap{
	"stamp": func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
}).Parse(`{{define "scan"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Scan a branch · {{.Product}}</title>{{template "style"}}</head><body{{if .Running}} data-autorefresh="5"{{end}}><main class="wide">
{{template "nav" "scan"}}
<div class="pagehead"><div><h1>Scan a branch</h1><div class="sub">Check any branch of a repository the GitHub App is installed on. The code is downloaded to a temporary folder on this engine's machine, checked, and deleted; only the findings are kept, and nothing leaves your environment.</div></div></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{if eq .Done "started"}}<div class="banner good"><strong>Scanning {{.Repo}}{{with .Branch}} at {{.}}{{end}}.</strong> It runs on the engine, not in this page, so you can go anywhere and come back. The finished scan appears under Scanned branches, and its findings on Findings.</div>
{{else}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}{{end}}
{{template "ghstatus" .GH}}
{{if and .User .Repos}}<div class="card"><form method="get" action="/scan" class="grid2" style="align-items:end"><label>Repository<select name="repo" data-autosubmit><option value="">Choose…</option>{{range .Repos}}<option{{if eq . $.Repo}} selected{{end}}>{{.}}</option>{{else}}<option disabled>No repositories yet</option>{{end}}</select></label></form>
{{with .BranchList}}<form id="scanform" method="post" action="/scan" class="grid2 scanform" style="align-items:end;margin-top:12px"><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{$.Repo}}">
<label>Branch<select name="branch">{{range .}}<option value="{{.Name}}"{{if eq .Name $.Default}} selected{{end}}>{{.Name}}{{if eq .Name $.Default}} (default){{end}}{{if .Protected}} · protected{{end}}</option>{{end}}</select></label>
<div class="askmodel">{{if $.Assist}}<label class="inlinecheck"><input type="checkbox" name="assist" value="1"{{if $.AssistOn}} checked{{end}}> <strong>Ask the model about these findings</strong> <span class="muted">({{$.Model}})</span></label>
<div class="muted">It checks each rule finding, drafts a fix where the rule has none, and looks at functions no rule matched. The code of those functions is sent to your model provider, with likely secrets removed. A whole repository is a lot of code, so this is off unless you tick it, and it stops at the run budget. Leave it unticked and the scan is the rules alone, which takes seconds.</div>
{{else}}<div class="muted"><strong>Model assist is off.</strong> With a model configured it would check each finding, draft fixes where a rule has none, and look at functions no rule matched. Turn it on in <a href="/settings">Settings</a> (<span class="code">llm.enabled</span>).</div>{{end}}</div>
<button type="submit">Scan this branch</button></form>
<div class="muted" style="margin-top:8px">Takes a few seconds to a few minutes, depending on the size of the code. Accept on a finding from a branch opens a pull request into that branch.</div>{{end}}</div>{{end}}
{{with .Running}}<h2>Scanning now</h2>
<div class="card table"><table><tr><th>Repository</th><th>Branch</th><th>Started</th><th>By</th><th>Model</th></tr>
{{range .}}<tr><td>{{.Repo}}</td><td class="code">{{.Branch}}</td><td>{{stamp .At}}</td><td>{{.By}}</td><td>{{if .Assist}}asked{{else}}<span class="muted">rules only</span>{{end}}</td></tr>{{end}}
</table></div>
<div class="muted">The scan runs on the engine, not in this page: you can go anywhere and come back. This list refreshes itself, and the finished scan appears below.</div>
{{end}}
<h2>Scanned branches</h2>
<div class="card table"><table><tr><th>Repository</th><th>Branch</th><th>Commit</th><th>When</th><th>By</th><th class="num">Files</th><th>Findings</th><th>Model</th><th></th></tr>
{{range .Scans}}<tr><td>{{.Repo}}</td><td class="code">{{.Branch}}</td><td class="code">{{printf "%.7s" .Commit}}</td><td style="white-space:nowrap">{{stamp .At}}</td><td>{{.By}}</td><td class="num">{{.Files}}</td>
<td><a href="/findings?repo={{.Repo}}&branch={{.Branch}}"><span class="sev critical">{{.Critical}}</span> <span class="sev high">{{.High}}</span> <span class="sev low">{{.Low}}</span></a></td>
<td class="modelcell">{{with .Model}}{{.}}{{else}}<span class="muted">rules only</span>{{end}}
{{$row := .}}{{with .Routes}}<div class="routes">{{range .}}<a class="tag route {{.Key}}" href="/findings?repo={{$row.Repo}}&branch={{$row.Branch}}&how={{.Key}}">{{.Name}} {{.N}}</a>{{end}}</div>{{end}}</td>
<td><div class="icons"><form method="post" action="/scan"><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="branch" value="{{.Branch}}">{{if .Model}}<input type="hidden" name="assist" value="1">{{end}}<button class="ib" type="submit" title="{{if .Model}}Scan again, with the model{{else}}Scan again, rules only{{end}}" aria-label="Scan again"><svg viewBox="0 0 24 24"><path d="M20 12a8 8 0 1 1-2.3-5.7M20 4v5h-5"/></svg></button></form>
<form method="post" action="/scan/forget"><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="branch" value="{{.Branch}}"><button class="ib no" type="submit" title="Remove this scan and its findings" aria-label="Remove"><svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg></button></form></div></td></tr>
{{else}}<tr><td colspan="9" class="muted">No branch scanned yet.</td></tr>{{end}}</table></div>
{{with .Pager}}{{template "pager" .}}{{end}}
<p class="muted">From a terminal: <span class="code">{{.Binary}} scan --github owner/name --branch feature/x</span></p>
</main></body></html>{{end}}`))
