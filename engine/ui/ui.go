// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package ui is the engine's local, read-only web UI.
//
// In this milestone it shows rule-bundle status and offers the manual upload
// path for air-gapped installs. Uploads go through install.Installer.Import,
// the same code the CLI and the inbox watcher use. Anything that changes
// state (upload, rollback) needs the UI token; viewing does not.
package ui

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tomosuai/tomosu/engine/accesskeys"
	"html/template"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/explain"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/install"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/transfer"
)

// Config configures the UI handler.
type Config struct {
	// OnForgeSignIn is told who signed in with GitLab or Bitbucket and the
	// groups or workspaces of the repositories they can push to, for the
	// learning signals' identity section.
	OnForgeSignIn func(host string, u forge.User, groups []string)
	Installer     *install.Installer
	// Token authorizes uploads and rollbacks. Required.
	Token string
	// InboxDir is shown on the page when a watcher is running.
	InboxDir string
	// Runtime, when set (by `run`), adds live services, endpoints and their
	// links to code.
	Runtime Runtime
	// Recs, when set, adds the joined findings list with fixes, reasoning and
	// Accept / Reject.
	Recs Recs
	// Agent, when set (model assist is on), adds the "Recent agent work"
	// panel and the weekly digest.
	Agent Agent
	// Console, when set (by `run`), adds the dashboard, settings, rules
	// editor, integrations, contributions, indexes and setup health pages.
	Console Console
	// GitHub, when set, offers Connect GitHub (the customer's own app) and
	// sign-in with GitHub instead of the start-up key.
	GitHub *GitHub
	// Branches scans branches through the GitHub App (the Pre-Merge page).
	Branches BranchScanner
	// Names returns category and rule display names by id.
	Names func() (categories, checks map[string]string)
	// UnlockCode is a one-time code for the unlock link printed at start.
	UnlockCode string
	// FixPRs, when set, opens fix pull requests on Accept (needs GitHub).
	FixPRs FixPRs
	// Memory is model assist's local memory, for the Agent memory page.
	Memory MemoryStore
	// Purge deletes stored data on request (Indexes & storage). Nil hides it.
	Purge Purger
	// Audit builds audit reports.
	Audit AuditSource
	// Keys are the access keys admins create (Settings → Access keys or the
	// `keys` command). Each works like the start-up key.
	Keys *accesskeys.Store
	// LocalConsole says the console is reachable only from this computer
	// (for example a container published on 127.0.0.1). Like a visit from
	// 127.0.0.1, it allows first-time setup without a key.
	LocalConsole bool
	// ReadAccess returns run.console_read: auto (the default), sign-in or
	// open. See readaccess.go.
	ReadAccess func() string
	// ConsoleHosts returns run.console_hosts: host names the console
	// answers to besides localhost, 127.0.0.1 and ::1. See hosts.go.
	ConsoleHosts func() []string
	// Restart, when set (by `run`), restarts the engine in place: a clean
	// shutdown, then the same command again. Settings that need a restart
	// offer it in the console.
	Restart func()
	// AutoFixModel, when set, returns the customer's own model while model
	// assist is on, for Tomosu Agent's Auto Fix review on the Findings page.
	AutoFixModel func() (models.Config, bool)
	// Forges, when set, offers GitLab and Bitbucket on Connect: the
	// customer's own OAuth application, sign-in, branch scans and fix
	// merge or pull requests.
	Forges *forge.Store
	// PRI, when set, links the console to Tomosu cloud: sign up with Google
	// or GitHub from the PRI card, and the card shows the real score. Nil
	// leaves the card a locked preview.
	PRI PRI
	// ProRules are the Pro rules of a Pro account (nil: the page explains Pro).
	ProRules ProRules
	// Fixes, when set, follows each accepted fix from its pull request to
	// production (fix safety, phase 1): a timeline on the finding page and
	// Fixes in flight on the Dashboard. Nil hides both.
	Fixes FixTimelines
	// FixSafety, when set, unlocks fix safety's paid steps for an account
	// whose plan includes them: verdicts on the timeline and the revert
	// pull request.
	FixSafety FixSafety
	// Graph, when set, is the free Production Context Graph (/graph and
	// the "How this connects" card on findings). Nil hides both.
	Graph ContextGraph
	// Signals, when set, shows the learning signals the engine sends to
	// Tomosu cloud (/audit/signals). Usage, when set, counts page and feature use
	// for them; it is called once per request and must be quick.
	Signals SignalsSource
	Usage   func(name string)
}

// Agent supplies model assist's recent work and digest.
type Agent interface {
	Recent(n int) []agentmem.Entry
	Digest(since time.Time) agentmem.Digest
}

// MinTokenLen is the shortest accepted token.
const MinTokenLen = 16

// NewToken returns a random one-time token.
func NewToken() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Handler returns the UI's HTTP handler.
func Handler(cfg Config) (http.Handler, error) {
	if cfg.Installer == nil && cfg.Runtime == nil {
		return nil, errors.New("ui: nothing to show (no rules installer and no runtime)")
	}
	if len(cfg.Token) < MinTokenLen {
		return nil, errors.New("ui: token must be at least 16 characters")
	}
	s := &server{cfg: cfg, sess: &sessions{m: map[string]*session{}}, conn: &connecting{m: map[string]time.Time{}}, unlock: &unlockCodes{m: map[string]time.Time{}}, cli: &cliLogins{m: map[string]*cliLogin{}}}
	if cfg.GitHub != nil && cfg.GitHub.Store != nil {
		if db := cfg.GitHub.Store.DB(); db != nil {
			// sessions.json is what older versions kept in <data dir>/github.
			_ = db.ImportDoc(sessionsDoc, filepath.Join(filepath.Dir(cfg.GitHub.Store.Dir()), "github", "sessions.json"))
			s.sess.db = db
			s.sess.load(cfg.Token)
		}
	}
	if cfg.UnlockCode != "" {
		s.unlock.add(cfg.UnlockCode)
	}
	// Findings of repositories the person cannot open stay hidden
	// (readaccess.go); rawRecs is the store itself.
	s.rawRecs = cfg.Recs
	if cfg.Recs != nil {
		s.cfg.Recs = visibleRecs{cfg.Recs}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.root)
	mux.HandleFunc("GET /runtime", s.home)
	mux.HandleFunc("GET /runtime/report", s.runtimeReport)
	mux.HandleFunc("GET /rules", s.page)
	mux.HandleFunc("GET /services/{id}", s.servicePage)
	if cfg.Recs != nil {
		mux.HandleFunc("GET /findings", s.recsPage)
		mux.HandleFunc("GET /findings/{id}", s.recPage)
		mux.HandleFunc("GET /api/findings", s.apiRecs)
		mux.HandleFunc("GET /api/findings/{id}", s.apiRec)
		mux.HandleFunc("GET /api/findings/{id}/patch", s.apiPatch)
		mux.HandleFunc("POST /api/findings/{id}/accept", s.react(graph.ReactionAccepted))
		mux.HandleFunc("POST /api/findings/pr", s.batchPR)
		mux.HandleFunc("POST /api/findings/{id}/reject", s.react(graph.ReactionRejected))
	} else {
		mux.HandleFunc("GET /findings", s.findingsPage)
	}
	mux.HandleFunc("GET /api/runtime/findings", s.runtimeFindings)
	mux.HandleFunc("GET /api/runtime/status", s.runtimeStatus)
	mux.HandleFunc("GET /api/runtime/services", s.runtimeServices)
	mux.HandleFunc("GET /api/runtime/services/{id}", s.runtimeService)
	mux.HandleFunc("GET /favicon.svg", serveLogo("favicon"))
	mux.HandleFunc("GET /static/logo-light.svg", serveLogo("light"))
	mux.HandleFunc("GET /static/logo-dark.svg", serveLogo("dark"))
	mux.HandleFunc("GET /static/", serveStatic)
	mux.HandleFunc("GET /api/tasks", s.apiTasks)
	s.autofixRoutes(mux)
	s.bulkReactRoutes(mux)
	s.gateRoutes(mux)
	s.priRoutes(mux)
	s.profileRoutes(mux)
	s.proRulesRoutes(mux)
	s.fixSafetyRoutes(mux)
	s.graphRoutes(mux)
	s.forgeRoutes(mux)
	s.consoleRoutes(mux)
	s.authRoutes(mux)
	s.cliLoginRoutes(mux)
	s.unlockRoutes(mux)
	s.ruleNewRoutes(mux)
	s.restartRoutes(mux)
	s.scanRoutes(mux)
	s.fixPRRoutes(mux)
	s.memoryRoutes(mux)
	s.purgeRoutes(mux)
	s.auditRoutes(mux)
	s.keyRoutes(mux)
	s.agentAskRoutes(mux)
	mux.HandleFunc("GET /agent", s.agentPage)
	mux.HandleFunc("GET /api/agent", s.apiAgent)
	mux.HandleFunc("GET /api/rules/status", s.status)
	mux.HandleFunc("POST /api/rules/import", s.upload)
	mux.HandleFunc("POST /api/rules/rollback", s.rollback)
	s.signalsRoutes(mux)
	return secure(s.readGate(s.counting(mux))), nil
}

type server struct {
	cfg Config
	// uploading is set while a rule bundle upload from a key in the header
	// or an admin session is being read; uploadingByForm for one whose key,
	// if any, is in the form (upload).
	uploading, uploadingByForm atomic.Bool
	// rawRecs is cfg.Recs before findings are hidden per person, for the
	// optional interfaces the store also implements.
	rawRecs Recs
	sess    *sessions
	conn    *connecting
	unlock  *unlockCodes
	// cli are terminal sign-ins waiting for the person (clilogin.go).
	cli *cliLogins
	// restart says a saved change needs a restart to take effect.
	restart pendingRestart
	// plans are Auto Fix plans waiting to be applied.
	plans planStore
	// gates are CI/CD check results waiting to be shown (a pull request
	// that was held back).
	gates gateStore
	// tasks are console actions running in the background (tasks.go).
	tasks taskStore
	// public remembers which scanned repositories are public (publicscan.go).
	public publicRepos
}

func secure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func wantsHTML(r *http.Request) bool { return r.FormValue("format") == "html" }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Installer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "rule management is not configured"})
		return
	}
	st, err := s.cfg.Installer.Status()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// Upload size limit for the whole multipart request.
const maxUpload = install.MaxBundleBytes + 2*install.MaxSignatureBytes + (1 << 20)

func (s *server) upload(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Installer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "rule management is not configured"})
		return
	}
	// Who is sending it is checked before the (large) body is read when it
	// can be: a key in the Authorization header or an admin's browser
	// session. Older scripts send the key as a form field, which can only be
	// read with the body; those uploads get their own single slot, so they
	// can neither pile up nor keep an admin from uploading. Either way one
	// upload is read at a time per slot and its temporary files are removed
	// (review C5). The anti-forgery value travels in the form, so the full
	// check runs again once it is read.
	slot := &s.uploading
	if !s.mayUpload(r) {
		if r.Header.Get("Authorization") != "" || !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			// JSON: respond would read the body to look for format=html.
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unlock this browser first (/unlock), or send the start-up key"})
			return
		}
		slot = &s.uploadingByForm
	}
	if !slot.CompareAndSwap(false, true) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "another rule bundle is being uploaded; try again in a moment"})
		return
	}
	defer slot.Store(false)
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		s.respond(w, r, http.StatusBadRequest, nil, "upload could not be read: "+err.Error())
		return
	}
	defer r.MultipartForm.RemoveAll()
	if !s.authorized(r) {
		s.respond(w, r, http.StatusUnauthorized, nil, "unlock this browser first (/unlock), or send the start-up key")
		return
	}
	in := install.Input{Source: "ui"}
	var err error
	var name string
	if in.Bundle, name, err = formFile(r.MultipartForm, "bundle", install.MaxBundleBytes); err != nil {
		s.respond(w, r, http.StatusBadRequest, nil, "bundle: "+err.Error())
		return
	}
	in.Name = name
	if in.Signature, _, err = formFile(r.MultipartForm, "signature", install.MaxSignatureBytes); err != nil {
		s.respond(w, r, http.StatusBadRequest, nil, "signature: "+err.Error())
		return
	}
	if in.Manifest, _, err = formFile(r.MultipartForm, "manifest", 1<<20); err != nil && !errors.Is(err, http.ErrMissingFile) {
		s.respond(w, r, http.StatusBadRequest, nil, "manifest: "+err.Error())
		return
	}
	res, err := s.cfg.Installer.Import(in)
	if err != nil {
		s.respond(w, r, http.StatusInternalServerError, nil, err.Error())
		return
	}
	s.respond(w, r, codeFor(res), &res, "")
}

func (s *server) rollback(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Installer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "rule management is not configured"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if !s.authorized(r) {
		s.respond(w, r, http.StatusUnauthorized, nil, "unlock this browser first (/unlock), or send the start-up key")
		return
	}
	res, err := s.cfg.Installer.Rollback("ui")
	if err != nil {
		s.respond(w, r, http.StatusInternalServerError, nil, err.Error())
		return
	}
	s.respond(w, r, codeFor(res), &res, "")
}

// mayUpload is the check that needs no body: a key in the Authorization
// header, or an admin's browser session.
func (s *server) mayUpload(r *http.Request) bool {
	if tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); tok != "" {
		if _, _, scope, ok := s.keyFull(tok); ok && scope == accesskeys.ScopeAdmin {
			return true
		}
	}
	se := s.session(r)
	return se != nil && s.isAdmin(se)
}

func codeFor(res install.Result) int {
	if res.Outcome == install.Rejected {
		return http.StatusUnprocessableEntity
	}
	return http.StatusOK
}

func formFile(f *multipart.Form, field string, max int64) ([]byte, string, error) {
	if f == nil || len(f.File[field]) == 0 {
		return nil, "", http.ErrMissingFile
	}
	fh := f.File[field][0]
	file, err := fh.Open()
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	b, err := transfer.ReadLimited(file, max)
	return b, fh.Filename, err
}

func (s *server) respond(w http.ResponseWriter, r *http.Request, code int, res *install.Result, errMsg string) {
	if !wantsHTML(r) {
		if res != nil {
			writeJSON(w, code, res)
		} else {
			writeJSON(w, code, map[string]string{"error": errMsg})
		}
		return
	}
	s.render(w, code, res, errMsg)
}

func (s *server) page(w http.ResponseWriter, r *http.Request) { s.render(w, http.StatusOK, nil, "") }

type view struct {
	Nav     bool
	Product string
	Status  *install.Status
	Result  *install.Result
	Error   string
	Inbox   string
}

func (s *server) render(w http.ResponseWriter, code int, res *install.Result, errMsg string) {
	st := &install.Status{}
	if s.cfg.Installer == nil {
		errMsg = "Rule management is not configured for this engine."
	} else if got, err := s.cfg.Installer.Status(); err != nil {
		errMsg = err.Error()
	} else {
		st = got
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = pageTmpl.ExecuteTemplate(w, "rules", view{Nav: s.cfg.Runtime != nil, Product: brand.DisplayName, Status: st, Result: res, Error: errMsg, Inbox: s.cfg.InboxDir})
}

var pageTmpl = template.Must(template.New("page").Funcs(template.FuncMap{
	"when": func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		return t.UTC().Format("2006-01-02 15:04 UTC")
	},
	"short": func(s string) string {
		if len(s) > 12 {
			return s[:12]
		}
		return s
	},
	"pct":  func(f float64) string { return fmt.Sprintf("%.0f%%", f*100) },
	"pct1": func(f float64) string { return fmt.Sprintf("%.1f%%", f*100) },
	"msf": func(f float64) string {
		if f >= 1000 {
			return fmt.Sprintf("%.1f s", f/1000)
		}
		return fmt.Sprintf("%.0f ms", f)
	},
	"base":            func(p string) string { return p[strings.LastIndex(p, "/")+1:] },
	"sev":             severity,
	"stats":           explain.StatRows,
	"ev0":             ev0,
	"diffrows":        diffRows,
	"preview":         func(p string) []diffRow { return previewRows(p, 5) },
	"originclass":     originClass,
	"route":           finding.RouteOf,
	"routename":       func(k string) string { return finding.RouteName[k] },
	"routes":          routeCounts,
	"reasonlabel":     reasonLabel,
	"rejectreasons":   func() []string { return graph.RejectReasons },
	"count":           countFor,
	"sub":             func(a, b int) int { return a - b },
	"add":             func(a, b int) int { return a + b },
	"stagelabel":      stageLabel,
	"gcolor":          gColor,
	"fixlock":         func(back, what string) fixSafetyLock { return fixSafetyLock{Back: back, What: what} },
	"navitems":        func() []navItem { return navItems },
	"icon":            func(s string) template.HTML { return template.HTML(s) },
	"logo":            func() template.HTML { return template.HTML(logoSVG()) },
	"product":         func() string { return brand.DisplayName },
	"attribution":     func() string { return brand.Attribution },
	"scheduleChoices": func() any { return scheduleChoices },
	"bin":             func() string { return brand.BinaryName },
	"asset":           assetURL,
	"hasprefix":       strings.HasPrefix,
	"hassuffix":       strings.HasSuffix,
	"contribkind":     contribKind,
	"agentline":       agentLine,
	"agentshort":      agentShort,
	"list":            func(v ...string) []string { return v },
	"join":            strings.Join,
	// hasword says a space-separated list holds a word ("s3 gcs" has "s3").
	"hasword": func(list, w string) bool {
		for _, x := range strings.Fields(list) {
			if x == w {
				return true
			}
		}
		return false
	},
	"lower":     strings.ToLower,
	"pricard":   newPriCard,
	"stamp":     func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
	"flightrow": newFlightRow,
	"json": func(v any) string {
		b, _ := json.Marshal(v)
		return string(b)
	},
}).Parse(navHTML + pagerHTML + repoPickerHTML + ghStatusHTML + pageHTML + styleHTML + servicesHTML + serviceHTML + findingsHTML + recsHTML + restartingHTML + codeCardsHTML + autofixHTML + bulkReactHTML + gateHTML + whyHTML + priHTML + priBannerHTML + profileHTML + cloudStripHTML + proRulesHTML + forgeHTML + fixSafetyHTML + ctxGraphHTML + teaserHTML + glanceHTML + architectureHTML))

const pageHTML = `{{define "rules"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}} rules</title>
{{template "style"}}</head><body><main>
{{if .Nav}}{{template "nav" "rules"}}{{end}}
<h1>{{.Product}} rules</h1>
<div class="muted">Local engine UI. Read-only except for the token-protected actions below.</div>
{{with .Result}}<div class="banner {{if eq .Outcome "rejected"}}bad{{else}}good{{end}}"><strong class="{{.Outcome}}">{{.Outcome}}</strong>
{{if .Version}} — {{.Channel}} {{.Version}}{{end}}{{with .Reason}}<div>{{.}}</div>{{end}}</div>{{end}}
{{with .Error}}<div class="banner bad"><strong class="rejected">error</strong><div>{{.}}</div></div>{{end}}

<h2>Active bundle</h2>
<div class="card">{{with .Status.Active}}<dl>
<dt>Channel</dt><dd>{{.Channel}}</dd><dt>Version</dt><dd>{{.Version}}</dd><dt>Created</dt><dd>{{when .CreatedAt}}</dd>
<dt>Checks</dt><dd>{{.Checks}}</dd><dt>Installed</dt><dd>{{when .InstalledAt}} via {{.Source}}</dd>
<dt>Signed by</dt><dd><code>{{.KeyID}}</code></dd><dt>Digest</dt><dd><code>{{short .Digest}}</code></dd>
{{with .LicenseExpiresAt}}<dt>License expires</dt><dd>{{when .}}</dd>{{end}}
</dl>{{else}}<span class="muted">No bundle installed through this data directory yet.</span>{{end}}
{{with .Status.Previous}}<p class="muted">Previous: {{.Channel}} {{.Version}} (created {{when .CreatedAt}})</p>{{end}}</div>
{{with .Inbox}}<p class="muted">Watching inbox <code>{{.}}</code> for transfers.</p>{{end}}

<h2>Upload a bundle</h2>
<div class="card"><form method="post" action="/api/rules/import" enctype="multipart/form-data">
<input type="hidden" name="format" value="html">
<label>Bundle (.json)<input type="file" name="bundle" required></label>
<label>Signature (.json.sig)<input type="file" name="signature" required></label>
<label>Transfer manifest (.transfer.json, optional — adds checksum verification)<input type="file" name="manifest"></label>

<button type="submit">Verify and install</button>
</form></div>

{{if .Status.Previous}}<h2>Roll back</h2>
<div class="card"><form method="post" action="/api/rules/rollback">
<input type="hidden" name="format" value="html">

<button class="secondary" type="submit">Make the previous bundle active</button>
</form></div>{{end}}

<h2>Recent attempts</h2>
<div class="card table">{{if .Status.Attempts}}<table><tr><th>When</th><th>Via</th><th>Outcome</th><th>Bundle</th><th>Reason</th></tr>
{{range .Status.Attempts}}<tr><td>{{when .At}}</td><td>{{.Source}}</td><td class="{{.Outcome}}">{{.Outcome}}</td>
<td>{{if .Version}}{{.Channel}} {{.Version}}{{else}}{{.Name}}{{end}}</td><td>{{.Reason}}</td></tr>{{end}}</table>
{{else}}<span class="muted">None yet.</span>{{end}}</div>
</main></body></html>{{end}}`

const styleHTML = `{{define "style"}}<script src="{{asset "theme.js"}}"></script><style>
:root{--bg:#fafaf8;--fg:#1d1d1b;--muted:#6b6b66;--line:#e2e1dc;--card:#fff;--ok:#1f7a4d;--bad:#b3261e;--accent:#2f5bd3;--on-accent:#fff}
@media (prefers-color-scheme:dark){:root:not([data-theme=light]){--bg:#161615;--fg:#ecebe7;--muted:#a3a29c;--line:#33322f;--card:#1f1f1d;--ok:#5cc28f;--bad:#f2867d;--accent:#8aa8ff;--on-accent:#10162b;color-scheme:dark}}
:root[data-theme=dark]{--bg:#161615;--fg:#ecebe7;--muted:#a3a29c;--line:#33322f;--card:#1f1f1d;--ok:#5cc28f;--bad:#f2867d;--accent:#8aa8ff;--on-accent:#10162b;color-scheme:dark}:root[data-theme=light]{color-scheme:light}
[hidden]{display:none!important}*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.5 system-ui,sans-serif}
main{max-width:860px;margin:0 auto;padding:24px 16px 48px}h1{font-size:20px;margin:0 0 4px}h2{font-size:15px;margin:28px 0 8px}
.muted{color:var(--muted)}.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:16px}
dl{display:grid;grid-template-columns:max-content 1fr;gap:4px 16px;margin:0}dt{color:var(--muted)}dd{margin:0;overflow-wrap:anywhere}
table{width:100%;border-collapse:collapse;font-size:13px}th,td{text-align:left;padding:6px 8px;border-bottom:1px solid var(--line);vertical-align:top}
.table{overflow-x:auto}.installed,.already-current{color:var(--ok)}.rejected{color:var(--bad)}.pending{color:var(--muted)}
.banner{padding:12px 16px;border-radius:10px;margin:16px 0;border:1px solid}.banner.good{border-color:var(--ok)}.banner.bad{border-color:var(--bad)}
form{display:grid;gap:10px}label{display:grid;gap:4px;font-size:13px;color:var(--muted)}input{font:inherit;color:var(--fg)}
input[type=password]{padding:8px;border:1px solid var(--line);border-radius:6px;background:var(--bg)}
button{font:inherit;padding:8px 14px;border-radius:6px;border:1px solid var(--accent);background:var(--accent);color:var(--on-accent);cursor:pointer;justify-self:start}
button.secondary{background:transparent;color:var(--accent)}code{font-size:13px}
nav{display:flex;gap:16px;margin:0 0 20px;font-size:14px;flex-wrap:wrap}nav a{color:var(--accent);text-decoration:none}nav a.on{color:var(--fg);font-weight:600}
.num{text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}.code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12px}
.actions{display:flex;flex-wrap:wrap;gap:8px;align-items:center;margin-top:10px;padding-top:10px;border-top:1px solid var(--line)}
form.inline{display:flex;gap:6px;align-items:center;margin:0}form.inline input[type=password]{width:130px}form.inline select{max-width:220px}
.chips{display:flex;flex-wrap:wrap;gap:8px;margin:8px 0}.chip{border:1px solid var(--line);border-radius:999px;padding:2px 10px;font-size:13px;background:var(--card)}
.warn{color:var(--bad)}.conf{font-size:12px;color:var(--muted)}a{color:var(--accent)}
.rec{margin-bottom:12px}.rec h3{margin:6px 0 2px;font-size:15px}.rec h3 a{color:var(--fg);text-decoration:none}
.origin.both{border-color:var(--bad);color:var(--bad)}.origin.rt{border-color:var(--accent);color:var(--accent)}
.seen{border-left:3px solid var(--bad);padding:4px 10px;margin:8px 0;font-size:14px}
pre.diff{background:var(--bg);border:1px solid var(--line);border-radius:8px;padding:8px 0;overflow-x:auto;font:12px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;margin:8px 0}
pre.diff span{display:block;padding:0 10px;white-space:pre;min-height:1.5em}pre.diff .add{background:color-mix(in srgb,var(--ok) 14%,transparent)}
pre.diff .del{background:color-mix(in srgb,var(--bad) 14%,transparent)}pre.diff .hunk{color:var(--muted)}
.tabs{gap:12px;border-bottom:1px solid var(--line);padding-bottom:8px}.grid2{display:grid;grid-template-columns:repeat(auto-fit,minmax(280px,1fr));gap:12px}
input[type=text],select{font:inherit;padding:8px;border:1px solid var(--line);border-radius:6px;background:var(--bg);color:var(--fg)}
ol.trail{margin:0;padding-left:20px;display:grid;gap:10px}ol.trail div{overflow-wrap:anywhere}
.pagehead{display:flex;align-items:flex-end;justify-content:space-between;gap:16px;flex-wrap:wrap;margin-bottom:12px}.pagehead .sub{color:var(--muted);font-size:14px;max-width:70ch}
.sev{display:inline-block;font-size:11px;font-weight:700;letter-spacing:.02em;text-transform:uppercase;border-radius:4px;padding:1px 6px;border:1px solid;white-space:nowrap}
.sev.critical{color:var(--bad);border-color:var(--bad);background:color-mix(in srgb,var(--bad) 10%,transparent)}
.sev.high{color:#b36b00;border-color:#b36b00;background:color-mix(in srgb,#b36b00 10%,transparent)}
@media (prefers-color-scheme:dark){:root:not([data-theme=light]) .sev.high{color:#f0b35a;border-color:#f0b35a}}:root[data-theme=dark] .sev.high{color:#f0b35a;border-color:#f0b35a}
.sev.low{color:var(--muted);border-color:var(--line)}
.rows{background:var(--card);border:1px solid var(--line);border-radius:10px}
.row{display:grid;grid-template-columns:76px 1fr auto;gap:12px;align-items:start;padding:12px 14px;border-top:1px solid var(--line)}.row:first-child{border-top:0}
.group>summary{cursor:pointer;padding:8px 14px 8px 92px;border-top:1px solid var(--line);font-size:13px;color:var(--muted)}
.group[open]>summary{border-bottom:1px solid var(--line)}
.group .row{background:color-mix(in srgb,var(--card) 92%,var(--fg) 8%)}
.scanbar{margin:12px 0}
.scanbar .track{height:4px;border-radius:3px;background:var(--line);overflow:hidden}
.scanbar .fill{height:100%;width:35%;border-radius:3px;background:var(--accent);animation:scanslide 1.4s ease-in-out infinite}
.scanbar .what{margin-top:6px;font-size:13px;color:var(--muted)}
@keyframes scanslide{0%{margin-left:-35%}100%{margin-left:100%}}
@media (prefers-reduced-motion:reduce){.scanbar .fill{animation:none;width:100%;opacity:.5}}
.inlinecheck{display:flex;gap:8px;align-items:center;font-size:14px}
.askmodel{grid-column:1/-1;margin:4px 0 2px;padding:10px 12px;border:1px solid var(--line);border-radius:8px}
.modelcell{font-size:12px;color:var(--muted);max-width:320px}
.tag.route,.chip.route{border-color:color-mix(in srgb,var(--accent) 45%,var(--line));background:color-mix(in srgb,var(--accent) 10%,transparent)}
.tag.route.model-found,.chip.route.model-found,.tag.route.model-fix,.chip.route.model-fix{border-color:color-mix(in srgb,var(--ok) 45%,var(--line));background:color-mix(in srgb,var(--ok) 10%,transparent)}
.tag.route.guidance,.chip.route.guidance{border-color:var(--line);background:transparent;color:var(--muted)}
.howmade{margin:-4px 0 10px;max-width:70ch}
.routes{display:flex;flex-wrap:wrap;gap:4px;margin-top:6px}.routes a{text-decoration:none}
.repopicker{align-items:center}.repopicker label.inline{display:flex;gap:8px;align-items:center;margin:0}
.repopicker select{min-width:16rem}
/* The preview is a grid child, so it needs min-width:0 or its longest line
   sets the column's width and pushes the row's other cells over each other.
   Whole lines only: a max-height that cuts one in half reads as a bug. */
pre.diff.preview{margin:6px 0 0;font-size:12px;line-height:1.5;border-radius:6px;min-width:0;max-width:100%;overflow-x:auto;overflow-y:hidden}
.row>div{min-width:0}
.scanbar{position:sticky;top:0;z-index:30;background:var(--card);border-bottom:1px solid var(--line)}
.scanbar .fill{height:3px;width:30%;background:var(--accent);animation:scanslide 1.6s ease-in-out infinite}
.scanbar .what{padding:6px 16px 7px;font-size:13px;color:var(--muted)}
.scanbar .what strong{color:var(--fg)}
.batchpr{gap:10px}.prrepo{display:inline-flex;gap:8px;align-items:center;flex-wrap:wrap}
.prlink{display:inline-flex;gap:5px;align-items:center;text-decoration:none;border:1px solid var(--line);border-radius:999px;padding:3px 10px;font-size:13px}
.prlink.open{border-color:color-mix(in srgb,var(--ok) 50%,var(--line));color:var(--ok)}
.prlink.merged{border-color:color-mix(in srgb,var(--accent) 50%,var(--line));color:var(--accent)}
svg.pri{width:14px;height:14px;fill:none;stroke:currentColor;stroke-width:1.6;stroke-linecap:round;stroke-linejoin:round}
.batchpr button{display:inline-flex;gap:6px;align-items:center}
.kinds{display:flex;flex-wrap:wrap;gap:4px;margin:2px 0 6px}
details.idx>summary{cursor:pointer;font-size:13px}
table.inner{width:100%;margin-top:8px;font-size:13px}table.inner th{font-weight:600}
.tag.bad{border-color:var(--bad);color:var(--bad)}
@keyframes scanslide{0%{margin-left:-30%}100%{margin-left:100%}}
@media (prefers-reduced-motion:reduce){.scanbar .fill{animation:none;width:100%;opacity:.5}}
.row .risk,.row .meta{overflow-wrap:anywhere}
.row .guidance{margin-top:4px;font-size:13px;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}

.row:hover{background:color-mix(in srgb,var(--accent) 4%,transparent)}
.row .t{font-weight:600;color:var(--fg);text-decoration:none}.row .t:hover{text-decoration:underline}
.row .meta{font-size:13px;color:var(--muted);margin-top:2px;overflow-wrap:anywhere}.row .risk{font-size:13px;margin-top:4px}
.row .tags{display:flex;gap:6px;flex-wrap:wrap;margin-top:6px}.tag{font-size:12px;border:1px solid var(--line);border-radius:999px;padding:0 8px;color:var(--muted)}
.tag.both{color:var(--bad);border-color:var(--bad)}.tag.rt{color:var(--accent);border-color:var(--accent)}.tag.state{color:var(--fg)}
.tiles{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px;margin:12px 0}
.tile{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:12px 14px}.tile b{display:block;font-size:24px;font-variant-numeric:tabular-nums}.tile span{color:var(--muted);font-size:13px}
.icons{display:flex;gap:4px;align-items:center}.icons form{display:inline;margin:0}.busy{pointer-events:none;opacity:.85;cursor:progress}.busy::before{content:"";display:inline-block;width:12px;height:12px;margin-right:8px;vertical-align:-1px;border:2px solid currentColor;border-right-color:transparent;border-radius:50%;animation:spin .7s linear infinite}
@keyframes spin{to{transform:rotate(360deg)}}@media (prefers-reduced-motion:reduce){.busy::before{animation:none;border-right-color:currentColor;opacity:.5}}
.pagertop .pager{margin:0 0 8px}
.btn.compact{padding:4px 10px;font-size:13px;line-height:20px;white-space:nowrap}
.ib{display:inline-grid;place-items:center;width:30px;height:30px;padding:0;border-radius:8px;border:1px solid var(--line);background:var(--card);color:var(--muted);cursor:pointer}
.ib svg{width:16px;height:16px;fill:none;stroke:currentColor;stroke-width:2.2;stroke-linecap:round;stroke-linejoin:round}
.ib.ok:hover{color:var(--ok);border-color:var(--ok)}.ib.no:hover{color:var(--bad);border-color:var(--bad)}.ib:focus-visible{outline:2px solid var(--accent)}
table.mt th{text-transform:none;letter-spacing:0;font-size:12.5px;font-weight:500;color:var(--muted);padding:10px 12px;white-space:nowrap}
table.mt td{padding:12px;vertical-align:middle}table.mt tr:last-child td{border-bottom:0}
table.mt th:first-child,table.mt td:first-child{padding-left:16px}table.mt th:last-child,table.mt td:last-child{padding-right:16px}
table.mt tr:hover td{background:color-mix(in srgb,var(--accent) 4%,transparent)}
table.mt .num{font-variant-numeric:tabular-nums;white-space:nowrap}table.mt .num.bad{color:var(--bad);font-weight:600}table.mt .warn{color:var(--warn)}
.cell2{display:flex;flex-direction:column;gap:2px;min-width:0}.cell2 .sub,.sub{font-size:12px;color:var(--muted)}
.strong{font-weight:600;text-decoration:none}a.strong:hover{text-decoration:underline}.nowrap{white-space:nowrap}
.clip{max-width:16ch;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.warnmark{color:var(--warn);cursor:help;white-space:nowrap}
.rbtn{display:inline-flex;align-items:center;gap:6px;height:30px;padding:0 11px;border:1px solid var(--line);border-radius:8px;background:var(--card);color:var(--fg);font-size:13px;font-weight:500;text-decoration:none;white-space:nowrap}
.rbtn svg{width:15px;height:15px;fill:none;stroke:currentColor;stroke-width:2;stroke-linecap:round;stroke-linejoin:round;color:var(--muted)}
.rbtn:hover{border-color:var(--accent);color:var(--accent)}.rbtn:hover svg{color:var(--accent)}.rbtn:focus-visible{outline:2px solid var(--accent);outline-offset:1px}
.newtag{display:none;font-size:10.5px;font-weight:600;line-height:16px;padding:0 6px;margin-left:2px;border-radius:999px;background:var(--accent);color:var(--on-accent)}.report.is-new .newtag{display:inline-block}
.report.is-new .rbtn{border-color:var(--accent);color:var(--accent);animation:reportpulse 1.8s ease-in-out infinite}.report.is-new .rbtn svg{color:var(--accent)}
@keyframes reportpulse{0%,100%{box-shadow:0 0 0 0 transparent}50%{box-shadow:0 0 0 3px color-mix(in srgb,var(--accent) 30%,transparent)}}@media (prefers-reduced-motion:reduce){.report.is-new .rbtn{animation:none}}
details.pop{position:relative;display:inline-block}details.pop>summary{list-style:none}details.pop>summary::-webkit-details-marker{display:none}
details.pop .menu{position:absolute;right:0;top:34px;z-index:5;background:var(--card);border:1px solid var(--line);border-radius:10px;box-shadow:0 6px 24px rgba(0,0,0,.12);padding:6px;min-width:230px;display:grid;gap:2px}
details.pop .menu button{background:none;border:0;color:var(--fg);text-align:left;padding:7px 10px;border-radius:6px;font-size:14px;width:100%}details.pop .menu button:hover{background:var(--bg)}
details.pop .menu .h{font-size:12px;color:var(--muted);padding:4px 10px}
.pager{display:flex;gap:6px;align-items:center;flex-wrap:wrap;margin:14px 0;font-size:14px}.pager a,.pager span{padding:4px 10px;border-radius:6px;text-decoration:none}
.pager a{border:1px solid var(--line)}.pager .on{background:var(--accent);color:var(--on-accent)}.pager .off{color:var(--muted)}.pager .count{margin-left:auto}
.filterbar{display:flex;gap:8px;flex-wrap:wrap;align-items:center;margin:8px 0 12px}.filterbar a{font-size:13px;border:1px solid var(--line);border-radius:999px;padding:3px 12px;text-decoration:none;color:var(--fg)}
.filterbar a.on{background:var(--fg);color:var(--bg);border-color:var(--fg)}
.lockbar{position:sticky;top:0;z-index:15;display:flex;gap:12px;align-items:center;justify-content:center;flex-wrap:wrap;padding:8px 16px;background:color-mix(in srgb,var(--accent) 10%,var(--bg));border-bottom:1px solid var(--line);font-size:14px}
.lockbar a{font-weight:600}.btn{display:inline-block;border:1px solid var(--accent);padding:8px 14px;border-radius:6px;background:var(--accent);color:var(--on-accent);text-decoration:none}.btn.secondary{background:transparent;color:var(--accent)}
form.rulenew{gap:12px}form.rulenew textarea,form.rulenew input[type=text]{width:100%}textarea{font:13px/1.5 ui-monospace,Menlo,monospace;padding:8px;border:1px solid var(--line);border-radius:6px;background:var(--bg);color:var(--fg)}
.empty{padding:28px;text-align:center;color:var(--muted)}
` + layoutCSS + modernCSS + polishCSS + featureCSS + priCSS + weekCSS + fixSafetyCSS + ctxGraphCSS + priBannerCSS + profileCSS + cloudStripCSS + proRulesCSS + teaserCSS + spacingCSS + seeMoreCSS + `</style><link rel="icon" href="/favicon.svg" type="image/svg+xml">{{end}}
`

// agentLine names a stored run summary ("model (anthropic x): ...") the way
// the console names model assist.
func agentLine(s string) string {
	if strings.HasPrefix(s, "model (") {
		return finding.Agent() + s[len("model"):]
	}
	return s
}

var agentCounts = regexp.MustCompile(`(\d+) confirmed, (\d+) doubted, (\d+) fix(?:es)? drafted, (\d+) new patterns?`)

// agentShort is a run summary in a few words: what it verified, drafted
// and found, and whether it stopped early. The full line is the tooltip.
func agentShort(s string) string {
	m := agentCounts.FindStringSubmatch(s)
	if m == nil {
		return agentLine(s)
	}
	out := m[1] + " verified · " + m[3] + " fixes drafted · " + m[4] + " found"
	if strings.Contains(s, "stopped early") {
		out += " · stopped early"
		if strings.Contains(s, "llm.max_run_time") {
			out += ": out of time"
		}
	}
	return out
}
