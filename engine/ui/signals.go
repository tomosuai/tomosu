// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"encoding/json"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// Shared data: the learning signals this engine sends to Tomosu cloud with
// no sign-in (naming people while identity is on), shown exactly as the next upload, with the
// switch that turns them off. The console also counts which pages and
// features are used (Config.Usage), as part of those signals.

// SignalsSource builds the next learning-signals payload (the running
// engine implements it).
type SignalsSource interface {
	Preview() (any, SignalsStatus, error)
}

// EveryText is the interval in words: "6 hours", "30 minutes".
func (st SignalsStatus) EveryText() string {
	d := st.Every
	switch {
	case d <= 0:
		return "—"
	case d%time.Hour == 0:
		n := int(d / time.Hour)
		if n == 1 {
			return "hour"
		}
		return strconv.Itoa(n) + " hours"
	default:
		return strconv.Itoa(int(d/time.Minute)) + " minutes"
	}
}

// SignalsStatus is the state of the learning-signals channel.
type SignalsStatus struct {
	On bool
	// Why says why they are off when On is false ("" for the channel
	// itself): the cloud turned off, or DO_NOT_TRACK.
	Why       string
	Open      bool // a real Tomosu cloud address is set
	Every     time.Duration
	Sent      int
	LastSent  time.Time
	LastError string
}

func (s *server) signalsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /audit/signals", s.signalsPage)
	// The first address of the page, kept so old links still work.
	mux.HandleFunc("GET /signals", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/audit/signals", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /api/signals/preview", s.signalsPreview)
}

func (s *server) signalsPreview(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Signals == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "learning signals need the running engine"})
		return
	}
	p, _, err := s.cfg.Signals.Preview()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *server) signalsPage(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName}
	if s.cfg.Signals != nil {
		p, st, err := s.cfg.Signals.Preview()
		data["St"], data["Live"] = st, true
		if err != nil {
			data["Error"] = err.Error()
		} else {
			b, _ := json.MarshalIndent(p, "", "  ")
			data["JSON"] = string(b)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = signalsTmpl.ExecuteTemplate(w, "signals", data)
}

var signalsTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`{{define "signals"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Shared data · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "audit"}}
<div class="pagehead"><div><h1>Shared data</h1><div class="sub">The learning signals this engine sends to {{product}} cloud with no sign-in, so rules get more precise for everyone. With identity on, they name the people who use it.</div></div></div>
{{if .Live}}{{with .St}}<div class="card"><table class="kv">
<tr><th>Sharing</th><td>{{if .On}}On{{else}}Off: nothing is sent{{with .Why}} ({{.}}){{end}}{{end}}</td></tr>
<tr><th>How often</th><td>Every {{.EveryText}}</td></tr>
<tr><th>Sent so far</th><td>{{.Sent}}{{if not .LastSent.IsZero}} · last {{stamp .LastSent}}{{end}}</td></tr>
{{if not .Open}}<tr><th>{{product}} cloud</th><td>Not set up in this build yet, so nothing leaves this engine.</td></tr>{{end}}
{{with .LastError}}<tr><th>Last try</th><td class="bad">{{.}} (it is tried again next time)</td></tr>{{end}}</table>
<p class="muted" style="margin-bottom:0">Turn it {{if .On}}off{{else}}on{{end}} in <a href="/settings">Settings → {{product}} cloud</a>, or from the terminal: <span class="code">{{bin}} settings set cloud.channels.signals={{if .On}}false{{else}}true{{end}}</span>. To send nothing at all to {{product}} cloud: <span class="code">{{bin}} cloud off</span> (your user account on this computer, all folders, no running engine needed), <span class="code">cloud.enabled: false</span>, or <span class="code">DO_NOT_TRACK=1</span> for these signals only. Every upload is listed in <a href="/audit#cloud">Audit reports</a>.</p></div>{{end}}
<h2>What is sent</h2>
<div class="card"><ul class="pclist">
<li>How each rule fared: shown, accepted, rejected (with the reason category), fixes merged, closed, kept or reverted, and time to fix.</li>
<li>What {{product}} Agent did: checks, drafts, patterns, requests and tokens, and the kind of model provider.</li>
<li>Scans and what they found, by rule, category, severity and route; runtime signals that fired.</li>
<li>Repositories shown as <em>Private repo</em> (public ones by name), and services under look-alike names, with counts only.</li>
<li>Which pages and features are used, setup checks (ok or not), setting names changed (never their values), and contributions.</li>
<li>How the product is used: the day this install started and reached its first scan, finding, accept and merged fix; which commands ran (by name only); the CI system and report formats; how many different people used it (a number, never who); scan time and size in ranges; error counts by type; and which locked cards were opened.</li>
<li>How it is set up: which code hosts are connected, whether telemetry arrives, the number of code indexes, whether {{product}} Agent and Pro rules are on, and each repository's main language and known frameworks.</li>
<li>Every scan (when, kind, how long, how many files and findings by severity and label), the open findings by severity, origin, category, rule, fix and age, what production sends (counts), the rules loaded, the size of the context graph and contributions by kind.</li>
<li><strong>Who and where</strong> (Settings → {{product}} cloud → <span class="code">cloud.channels.identity</span>, on by default): the login, user id and name of people who sign in or act here (GitHub, GitLab, Bitbucket), the organizations, groups and workspaces they work in, the organization each repository belongs to, and the names of <em>public</em> repositories. With it on, the look-alike names below can be matched to those people. Other repositories are shown only as <em>Private repo</em>. With it off, people appear only under look-alike names, and nobody seen while it is off is sent later.</li>
<li><strong>Which computer and folder</strong>: the install id (a one-way hash of this computer's machine id, or the install's random id with <span class="code">cloud.machine_key: false</span>), and a one-way hash of it and the folder the engine started from.</li>
<li>What each person does here (scans, accepts and rejects, fix pull requests, pages and commands), under their look-alike name. Repositories also carry a team key made with your team's secret from {{product}} cloud, so the same repository matches on every computer of your team; it cannot be turned back into the name.</li>
</ul><p class="muted">When you are signed in to {{product}} cloud, uploads are linked to your account there, so we can see how your team uses {{product}} and help you with it.</p><p class="muted" style="margin-bottom:0"><strong>Never sent:</strong> code, file paths, function or service names, private repository names, e-mail addresses, raw logs or traces, secrets, setting values, or anything you typed. Nothing counted while sharing is off is sent later.</p></div>
<h2>The next upload, exactly</h2>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
{{with .JSON}}<pre class="diff" data-nofold><span>{{.}}</span></pre>{{end}}
<p class="muted">Also from the command line: <span class="code">{{.Binary}} signals show</span>, or <span class="code">{{.Binary}} signals export --out DIR</span> for an engine with no connection.</p>
{{else}}<div class="banner">This page needs the running engine (<span class="code">run</span>).</div>{{end}}
</main></body></html>{{end}}`))

// usageName is the page or feature a request counts as, "" for none: a
// console page viewed, or one of the actions named in usageFeatures.
func usageName(r *http.Request) string {
	p := strings.Trim(r.URL.Path, "/")
	if r.Method == http.MethodPost {
		for _, f := range usageFeatures {
			if f.re.MatchString(p) {
				return "feature." + f.name
			}
		}
		return ""
	}
	if r.Method != http.MethodGet || strings.HasPrefix(p, "api/") || strings.HasPrefix(p, "static/") || strings.Contains(p, ".") {
		return ""
	}
	seg, _, _ := strings.Cut(p, "/")
	if seg == "" {
		seg = "dashboard"
	}
	if !rePageSeg.MatchString(seg) {
		return ""
	}
	return "page." + seg
}

var rePageSeg = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

var usageFeatures = []struct {
	re   *regexp.Regexp
	name string
}{
	{regexp.MustCompile(`^(api/)?findings/autofix$`), "auto-fix"},
	{regexp.MustCompile(`^api/findings/autofix/[^/]+/apply$`), "auto-fix-apply"},
	{regexp.MustCompile(`^(api/contributions/auto|contribute/plan)$`), "auto-contribute"},
	{regexp.MustCompile(`^api/contributions/auto/[^/]+/apply$`), "auto-contribute-apply"},
	{regexp.MustCompile(`^api/findings/[^/]+/accept$`), "accept"},
	{regexp.MustCompile(`^api/findings/[^/]+/reject$`), "reject"},
	{regexp.MustCompile(`^api/findings/bulk`), "bulk-decide"},
	{regexp.MustCompile(`^api/contributions$`), "contribute"},
	{regexp.MustCompile(`^api/contributions/correct$`), "correct-rule"},
	{regexp.MustCompile(`^api/scan`), "pre-merge-scan"},
	{regexp.MustCompile(`^pri/start$`), "pri-sign-up"},
	{regexp.MustCompile(`^api/pri/backfill$`), "score-past-scans"},
	{regexp.MustCompile(`^api/settings$`), "settings-saved"},
	{regexp.MustCompile(`^api/rules/import$`), "rules-import"},
}

// counting counts page and feature use for the learning signals.
func (s *server) counting(h http.Handler) http.Handler {
	if s.cfg.Usage == nil {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := usageName(r); n != "" {
			s.cfg.Usage(n)
			// The same use under the signed-in person, so the admin page can
			// show what each person does (sent under their look-alike key).
			if se := s.session(r); se != nil && !se.key && se.user.Login != "" {
				host := se.host
				if host == "" {
					host = "github"
				}
				s.cfg.Usage("who:" + host + ":" + se.user.Login + ":" + n)
			}
		}
		if n := teaserName(r); n != "" {
			s.cfg.Usage(n)
		}
		h.ServeHTTP(w, r)
	})
}

// teaserName is a teaser step for the learning signals, or "": a locked
// card or sign-up link opened (GET /pri with the page it came from) and a
// sign-up started (POST /pri/start). It names the console page the teaser
// was on ("teaser.dashboard.opened"), never anything typed.
func teaserName(r *http.Request) string {
	p := strings.Trim(r.URL.Path, "/")
	step, back := "", ""
	switch {
	case r.Method == http.MethodGet && p == "pri":
		q := r.URL.Query()
		if q.Get("done") != "" || q.Get("problem") != "" {
			return ""
		}
		step, back = "opened", q.Get("back")
	case r.Method == http.MethodPost && p == "pri/start":
		step, back = "signup", r.URL.Query().Get("back")
		if back == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			back = r.PostFormValue("back")
		}
	default:
		return ""
	}
	seg, _, _ := strings.Cut(strings.TrimPrefix(back, "/"), "/")
	seg, _, _ = strings.Cut(seg, "?")
	if seg == "" {
		seg = "pri"
	}
	if !rePageSeg.MatchString(seg) {
		return ""
	}
	return "teaser." + seg + "." + step
}
