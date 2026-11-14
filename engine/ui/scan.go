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
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// BranchScanner scans branches through the customer's GitHub App.
type BranchScanner interface {
	Branches(ctx context.Context, token, repo string) ([]ghscan.Branch, string, error)
	Scan(ctx context.Context, token, repo, branch, by string) (*ghscan.Scan, error)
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
}

func scanRows(sc []ghscan.Scan) []scanRow {
	out := make([]scanRow, 0, len(sc))
	for _, x := range sc {
		r := scanRow{Scan: x}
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
		"Repo": q.Get("repo"), "Done": q.Get("done"), "Problem": q.Get("problem")}
	if s.cfg.Branches != nil {
		rows := scanRows(s.cfg.Branches.Scans())
		pg := paginate(q, "page", len(rows), 15)
		data["Scans"], data["Pager"] = pageOf(rows, pg), pg
	}
	if se := s.githubSession(r); se != nil && s.cfg.Branches != nil {
		data["User"] = se.user.Login
		var repos []string
		for _, rp := range se.repos {
			repos = append(repos, rp.FullName)
		}
		sort.Strings(repos)
		data["Repos"] = repos
		if repo := q.Get("repo"); repo != "" {
			if _, ok := se.repos[strings.ToLower(repo)]; !ok {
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
	if _, ok := se.repos[strings.ToLower(repo)]; !ok {
		redirectOr(w, r, back, http.StatusForbidden, "you cannot reach "+repo+" through the GitHub App", nil)
		return
	}
	tok, user, err := s.GitHubToken(r.Context(), r)
	if err != nil {
		redirectOr(w, r, back, http.StatusUnauthorized, err.Error(), nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Minute)
	defer cancel()
	sc, err := s.cfg.Branches.Scan(ctx, tok, repo, branch, user.Login)
	if err != nil {
		redirectOr(w, r, back, http.StatusBadGateway, "The scan did not finish: "+err.Error(), nil)
		return
	}
	s.event("scan", user.Login, "scanned "+repo+" at "+branch)
	if wantsHTML(r) {
		http.Redirect(w, r, "/findings?"+url.Values{"repo": {repo}, "branch": {branch}, "done": {"scanned"}, "n": {strconv.Itoa(len(sc.Findings))}}.Encode(), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, sc)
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
		writeJSON(w, http.StatusOK, map[string]any{"scans": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scans": scanRows(s.cfg.Branches.Scans())})
}

var scanTmpl = template.Must(template.Must(pageTmpl.Clone()).Funcs(template.FuncMap{
	"stamp": func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
}).Parse(`{{define "scan"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Scan a branch · {{.Product}}</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "scan"}}
<div class="pagehead"><div><h1>Scan a branch</h1><div class="sub">Check any branch of a repository the GitHub App is installed on. The code is downloaded to a temporary folder on this engine's machine, checked, and deleted; only the findings are kept, and nothing leaves your environment.</div></div></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
{{if not .GitHubOn}}<div class="card">Connect GitHub first (<a href="/connect/github">Integrations → Connect GitHub</a>) and install the app on the repositories you want to scan.</div>
{{else if not .User}}<div class="card">Sign in with GitHub to choose a repository: the scan reads the code as you, so you only see repositories you can open on GitHub. <a class="btn" href="/auth/github/login?next=/scan">Sign in with GitHub</a></div>
{{else}}<div class="card"><form method="get" action="/scan" class="grid2" style="align-items:end"><label>Repository<select name="repo" data-autosubmit><option value="">Choose…</option>{{range .Repos}}<option{{if eq . $.Repo}} selected{{end}}>{{.}}</option>{{else}}<option disabled>The app is not installed on any repository you can open</option>{{end}}</select></label></form>
{{with .BranchList}}<form method="post" action="/scan" class="grid2" style="align-items:end;margin-top:12px"><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{$.Repo}}">
<label>Branch<select name="branch">{{range .}}<option value="{{.Name}}"{{if eq .Name $.Default}} selected{{end}}>{{.Name}}{{if eq .Name $.Default}} (default){{end}}{{if .Protected}} · protected{{end}}</option>{{end}}</select></label>
<button type="submit">Scan this branch</button></form>
<div class="muted" style="margin-top:8px">Takes a few seconds to a few minutes, depending on the size of the code. Accept on a finding from a branch opens a pull request into that branch.</div>{{end}}</div>{{end}}
<h2>Scanned branches</h2>
<div class="card table"><table><tr><th>Repository</th><th>Branch</th><th>Commit</th><th>When</th><th>By</th><th class="num">Files</th><th>Findings</th><th></th></tr>
{{range .Scans}}<tr><td>{{.Repo}}</td><td class="code">{{.Branch}}</td><td class="code">{{printf "%.7s" .Commit}}</td><td style="white-space:nowrap">{{stamp .At}}</td><td>{{.By}}</td><td class="num">{{.Files}}</td>
<td><a href="/findings?repo={{.Repo}}&branch={{.Branch}}"><span class="sev critical">{{.Critical}}</span> <span class="sev high">{{.High}}</span> <span class="sev low">{{.Low}}</span></a></td>
<td><div class="icons"><form method="post" action="/scan"><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="branch" value="{{.Branch}}"><button class="ib" type="submit" title="Scan again" aria-label="Scan again"><svg viewBox="0 0 24 24"><path d="M20 12a8 8 0 1 1-2.3-5.7M20 4v5h-5"/></svg></button></form>
<form method="post" action="/scan/forget"><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="branch" value="{{.Branch}}"><button class="ib no" type="submit" title="Remove this scan and its findings" aria-label="Remove"><svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg></button></form></div></td></tr>
{{else}}<tr><td colspan="8" class="muted">No branch scanned yet.</td></tr>{{end}}</table></div>
{{with .Pager}}{{template "pager" .}}{{end}}
<p class="muted">From a terminal: <span class="code">{{.Binary}} scan --github owner/name --branch feature/x</span></p>
</main></body></html>{{end}}`))
