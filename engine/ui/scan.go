package ui

// Scan a branch: pick a repository the GitHub App can reach and one of its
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
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// BranchScanner scans branches through the customer's GitHub App, or of
// any public repository.
type BranchScanner interface {
	Branches(ctx context.Context, token, repo string) ([]ghscan.Branch, string, error)
	Scan(ctx context.Context, req ScanRequest) (*ghscan.Scan, error)
	Scans() []ghscan.Scan
	Remove(repo, branch string) error
}

// ScanRequest is one scan to run.
type ScanRequest struct {
	Token, Repo, Branch, By string
	// Hosts, when set, is the GitHub to download from (public repositories
	// are read without the app); otherwise the app's.
	Hosts      *ghapp.Hosts
	Visibility string
	Progress   func(stage string, pct int)
}

func (s *server) scanRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /scan", s.scanPage)
	mux.HandleFunc("POST /scan", s.scanPost)
	mux.HandleFunc("POST /scan/forget", s.scanForget)
	mux.HandleFunc("GET /api/scans", s.apiScans)
	mux.HandleFunc("GET /api/scan-jobs", s.apiScanJobs)
	mux.HandleFunc("GET /api/scan-jobs/{id}", s.apiScanJob)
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
		pg := paginate(q, "page", len(rows), 10)
		data["Scans"], data["Pager"] = pageOf(rows, pg), pg
	}
	data["GH"] = s.ghStatus(r, "/scan")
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

// publicRepo checks that repo is a public repository and returns its exact
// name and default branch.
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

func (s *server) scanPost(w http.ResponseWriter, r *http.Request) {
	repo, branch := strings.TrimSpace(r.FormValue("repo")), strings.TrimSpace(r.FormValue("branch"))
	public := r.FormValue("public") == "1"
	back := "/scan?repo=" + url.QueryEscape(repo)
	if public {
		back = "/scan?public=" + url.QueryEscape(repo)
	}
	if s.cfg.Branches == nil {
		redirectOr(w, r, back, http.StatusNotFound, "scanning needs the running engine", nil)
		return
	}
	var req ScanRequest
	if public {
		if _, msg, ok := s.allow(r, scopeWrite, ""); !ok && !strings.Contains(msg, "no write access") {
			redirectOr(w, r, back, http.StatusUnauthorized, "Unlock this browser or sign in to scan: "+msg, nil)
			return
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
		req = ScanRequest{Repo: info.FullName, Branch: branch, By: s.actor(r), Hosts: &h, Visibility: "public"}
	} else {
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
		rp, ok := se.repoMap()[strings.ToLower(repo)]
		if !ok {
			redirectOr(w, r, back, http.StatusForbidden, "you cannot reach "+repo+" through the GitHub App", nil)
			return
		}
		tok, user, err := s.GitHubToken(r.Context(), r)
		if err != nil {
			redirectOr(w, r, back, http.StatusUnauthorized, err.Error(), nil)
			return
		}
		vis := "public"
		if rp.Private {
			vis = "private"
		}
		req = ScanRequest{Token: tok, Repo: repo, Branch: branch, By: user.Login, Visibility: vis}
	}
	if r.FormValue("async") == "1" {
		job := s.jobs.start(s, req)
		writeJSON(w, http.StatusAccepted, job.view())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Minute)
	defer cancel()
	sc, err := s.cfg.Branches.Scan(ctx, req)
	if err != nil {
		redirectOr(w, r, back, http.StatusBadGateway, "The scan did not finish: "+err.Error(), nil)
		return
	}
	s.event("scan", req.By, "scanned "+req.Repo+" at "+req.Branch)
	if wantsHTML(r) {
		http.Redirect(w, r, scanDoneURL(sc), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

// scanDoneURL is where a finished scan's findings are listed.
func scanDoneURL(sc *ghscan.Scan) string {
	return "/findings?" + url.Values{"repo": {sc.Repo}, "branch": {sc.Branch}, "done": {"scanned"}, "n": {strconv.Itoa(len(sc.Findings))}}.Encode()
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
<div class="pagehead"><div><h1>Scan</h1><div class="sub">Check a branch of any public repository, or of your own repositories through the GitHub App. The code is downloaded to a temporary folder on this engine's machine, checked, and deleted; only the findings are kept, and nothing leaves your environment.</div></div></div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}
<h2>Scan a public repository</h2>
<div class="card" id="public">{{with .PublicProblem}}<div class="banner bad" style="margin-top:0">{{.}}</div>{{end}}
<form method="get" action="/scan" class="grid2" style="align-items:end"><label>Public repository (owner/name, or paste its GitHub address)<input type="text" name="public" value="{{.Public}}" placeholder="for example psf/requests" required></label><button type="submit" class="secondary">Show branches</button></form>
{{with .PublicBranches}}<form method="post" action="/scan" class="grid2" style="align-items:end;margin-top:12px" data-scan-form><input type="hidden" name="format" value="html"><input type="hidden" name="public" value="1"><input type="hidden" name="repo" value="{{$.Public}}">
<label>Branch of {{$.Public}}<select name="branch">{{range .}}<option value="{{.Name}}"{{if eq .Name $.PublicDefault}} selected{{end}}>{{.Name}}{{if eq .Name $.PublicDefault}} (default){{end}}</option>{{end}}</select></label>
<button type="submit">Scan this branch</button></form>{{end}}
<div class="muted" style="margin-top:8px">No GitHub connection needed. Public repositories are read anonymously; GitHub allows about 60 requests an hour this way.</div></div>
<h2>Scan a branch of your repositories</h2>
{{template "ghstatus" .GH}}
{{if and .User .Repos}}<div class="card"><form method="get" action="/scan" class="grid2" style="align-items:end"><label>Repository<select name="repo" data-autosubmit><option value="">Choose…</option>{{range .Repos}}<option{{if eq . $.Repo}} selected{{end}}>{{.}}</option>{{else}}<option disabled>No repositories yet</option>{{end}}</select></label></form>
{{with .BranchList}}<form method="post" action="/scan" class="grid2" style="align-items:end;margin-top:12px" data-scan-form><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{$.Repo}}">
<label>Branch<select name="branch">{{range .}}<option value="{{.Name}}"{{if eq .Name $.Default}} selected{{end}}>{{.Name}}{{if eq .Name $.Default}} (default){{end}}{{if .Protected}} · protected{{end}}</option>{{end}}</select></label>
<button type="submit">Scan this branch</button></form>
<div class="muted" style="margin-top:8px">Takes a few seconds to a few minutes, depending on the size of the code. Accept on a finding from a branch opens a pull request into that branch.</div>{{end}}</div>{{end}}
<h2 id="scanned">Scanned branches</h2>
<div class="card table" id="scanned-list"><table><tr><th>Repository</th><th>Type</th><th>Branch</th><th>Commit</th><th>When</th><th>By</th><th class="num">Files</th><th>Findings</th><th></th></tr>
{{range .Scans}}<tr><td>{{.Repo}}</td><td>{{if eq .Visibility "public"}}<span class="chip">Public</span>{{else if eq .Visibility "private"}}<span class="chip">Private</span>{{else}}<span class="muted">—</span>{{end}}</td><td class="code">{{.Branch}}</td><td class="code">{{printf "%.7s" .Commit}}</td><td style="white-space:nowrap">{{stamp .At}}</td><td>{{.By}}</td><td class="num">{{.Files}}</td>
<td><a href="/findings?repo={{.Repo}}&branch={{.Branch}}"><span class="sev critical">{{.Critical}}</span> <span class="sev high">{{.High}}</span> <span class="sev low">{{.Low}}</span></a></td>
<td><div class="icons"><form method="post" action="/scan" data-scan-form><input type="hidden" name="format" value="html">{{if eq .Visibility "public"}}<input type="hidden" name="public" value="1">{{end}}<input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="branch" value="{{.Branch}}"><button class="ib" type="submit" title="Scan again" aria-label="Scan again"><svg viewBox="0 0 24 24"><path d="M20 12a8 8 0 1 1-2.3-5.7M20 4v5h-5"/></svg></button></form>
<form method="post" action="/scan/forget"><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="branch" value="{{.Branch}}"><button class="ib no" type="submit" title="Remove this scan and its findings" aria-label="Remove"><svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg></button></form></div></td></tr>
{{else}}<tr><td colspan="9" class="muted">No branch scanned yet.</td></tr>{{end}}</table></div>
<div id="scanned-pager">{{with .Pager}}{{template "pager" .}}{{end}}</div>
<p class="muted">From a terminal: <span class="code">{{.Binary}} scan --github owner/name --branch feature/x</span> (add <span class="code">--public</span> for a public repository without sign-in)</p>
<div id="scanjobs" class="scanjobs" aria-live="polite" hidden></div>
</main></body></html>{{end}}`))
