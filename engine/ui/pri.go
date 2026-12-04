// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The PRI card: the Production Reliability Index on the Findings page (for the
// chosen repository), on each service page and as a column on Runtime.
//
// It is locked until someone signs up for Tomosu cloud with Google or GitHub:
// the card shows a partly filled ring with a blurred sample,
// the three bands, and the way to unlock it. Signing up links this engine to
// the cloud, which scores the measurements the engine sends (package pri, run
// by package cloudclient); then the card shows the real score.
//
// The sign-up is a browser round trip with a one-time code and PKCE: the
// engine makes a random state and verifier, sends the browser to the cloud
// (POST /pri/start, an admin action), and the cloud sends it back to
// /pri/callback with a code. The code is useless without the verifier, which
// never leaves this process, and the state is single use, so a callback that
// this engine did not start is refused. Without a PRI link configured (no
// `cloud` settings), the card stays a locked preview.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/pri"
)

// PRI is the link to Tomosu cloud, as the console uses it. *cloudclient.Link
// implements it; a nil PRI leaves the card a locked preview.
type PRI interface {
	Open() bool
	CloudURL() string
	Status() cloudclient.Status
	Start(provider, returnURL string) (string, error)
	Complete(ctx context.Context, state, code string) error
	// Lookup snapshots the sign-in and scores once and returns a lookup by
	// kind (pri.KindRepo or pri.KindService) and name, for a whole page.
	Lookup() func(kind, name string) (cloudclient.Score, bool)
	SignOut() error
	Trigger()
	// Preview is exactly what the next sync would send, without sending it.
	Preview(ctx context.Context) (pri.Payload, error)
}

// priBands are the three PRI bands, worst first, with their lower bounds.
var priBands = []struct {
	Name string
	From int
}{{"Fragile", 0}, {"Good", 50}, {"Reliable", 75}}

// priIndexNames are the indices a score is made of, in display order.
var priIndexNames = []struct{ Key, Name, About string }{
	{pri.FI, "Fragility", "stability, observability, dependency resilience and the share of rules that pass"},
	{pri.GC, "Guardrails", "how many of the rules that matter most are failing"},
	{pri.CV, "Code volatility", "how widely findings are spread over the code"},
	{pri.RS, "Runtime signals", "error rate and latency in production (needs OpenTelemetry data)"},
	{pri.DI, "Drift", "production passing less than pre-merge (needs OpenTelemetry data)"},
	{"dv", "Deployment velocity", "needs deploy events"},
	{"eei", "Escalation effort", "needs a ticketing integration"},
	{"ar", "Agent reliability", "for agentic code"},
}

// priView is the card lookup for one page: who is signed in and their scores,
// read once. A nil view (no PRI link) gives locked cards.
type priView struct {
	signed bool
	lookup func(kind, name string) (cloudclient.Score, bool)
	// updated is when the scores were last confirmed current.
	updated time.Time
	// backfill says saved scans can be scored after the fact.
	backfill bool
}

// priBackfiller scores the saved scans of a repository with their own dates
// (optional: *cloudclient.Link has it when the engine keeps scans).
type priBackfiller interface {
	Backfill(ctx context.Context, repo string) (int, error)
}

func (s *server) priView() *priView {
	if s.cfg.PRI == nil {
		return nil
	}
	st := s.cfg.PRI.Status()
	_, bf := s.cfg.PRI.(priBackfiller)
	return &priView{signed: st.SignedIn, lookup: s.cfg.PRI.Lookup(), updated: st.LastSync, backfill: bf}
}

// priCard is what a PRI card needs: what it is for, where to return, and the
// score when there is one.
type priCard struct {
	For  string // "demo/shop", "prod / shop-api"
	Kind string // repository, service
	Back string
	// Signed says someone is signed in, so the card is no longer a sign-up prompt.
	Signed bool
	// Score is the cloud's score for this target, nil until the first sync.
	Score *cloudclient.Score
	// Updated is when the score was last confirmed current: syncs that
	// find nothing changed keep the cloud's score but move this on.
	Updated time.Time
	// Synced says a sync has finished since sign-in, so a missing score is
	// not just a first sync still on its way.
	Synced bool
	// CanBackfill offers to score a repository's saved scans.
	CanBackfill bool
}

func newPriCard(v *priView, forWhat, kind, back string) priCard {
	c := priCard{For: forWhat, Kind: kind, Back: back}
	if v == nil {
		return c
	}
	c.Signed = v.signed
	c.Synced = v.signed && !v.updated.IsZero()
	c.CanBackfill = c.Synced && v.backfill && kind == "repository"
	if v.signed && forWhat != "" && v.lookup != nil {
		k := pri.KindService
		if kind == "repository" {
			k = pri.KindRepo
		}
		if sc, ok := v.lookup(k, forWhat); ok {
			c.Score = &sc
			c.Updated = v.updated
		}
	}
	return c
}

// Dash is the stroke length of the big ring (circumference 326.7).
func (c priCard) Dash() string {
	if c.Score == nil {
		return "0 326.7"
	}
	return fmt.Sprintf("%.1f 326.7", float64(clampPct(c.Score.PRI))/100*326.7)
}

// MiniDash is the same for the small ring (circumference 88).
func (c priCard) MiniDash() string {
	if c.Score == nil {
		return "0 88"
	}
	return fmt.Sprintf("%.1f 88", float64(clampPct(c.Score.PRI))/100*88)
}

func clampPct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// Age says how fresh the score is.
func (c priCard) Age() string {
	if c.Score == nil {
		return ""
	}
	at := c.Score.ComputedAt
	if c.Updated.After(at) {
		at = c.Updated
	}
	if at.IsZero() {
		return ""
	}
	d := time.Since(at)
	switch {
	case d < time.Minute:
		return "updated just now"
	case d < time.Hour:
		return fmt.Sprintf("updated %dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("updated %dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("updated %dd ago", int(d.Hours()/24))
}

// Pending says how many accepted fixes the score counts before they merge.
func (c priCard) Pending() string {
	if c.Score == nil || c.Score.AcceptedPending <= 0 {
		return ""
	}
	if c.Score.AcceptedPending == 1 {
		return "Includes 1 accepted fix not merged yet"
	}
	return fmt.Sprintf("Includes %d accepted fixes not merged yet", c.Score.AcceptedPending)
}

// Link is the PRI page for a card.
func (c priCard) Link() string {
	q := url.Values{}
	if c.For != "" {
		q.Set("for", c.For)
	}
	if c.Kind != "" {
		q.Set("kind", c.Kind)
	}
	if c.Back != "" {
		q.Set("back", c.Back)
	}
	if len(q) == 0 {
		return "/pri"
	}
	return "/pri?" + q.Encode()
}

func (s *server) priRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /pri", s.priPage)
	if s.cfg.PRI != nil {
		mux.HandleFunc("POST /pri/start", s.priStart)
		mux.HandleFunc("GET /pri/callback", s.priCallback)
		mux.HandleFunc("POST /pri/signout", jsonAnswers(s.priSignOut))
		mux.HandleFunc("POST /pri/backfill", jsonAnswers(s.priBackfill))
		mux.HandleFunc("POST /pri/sync", jsonAnswers(s.priSync))
		mux.HandleFunc("GET /api/pri/preview", s.priPreview)
	}
}

type priIndexRow struct {
	Name, About string
	Value       float64
	Has         bool
}

func (s *server) priPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	forWhat, kind := q.Get("for"), q.Get("kind")
	data := map[string]any{"Product": brand.DisplayName, "Bands": priBands, "For": forWhat, "Kind": kind, "Back": priBack(r),
		"Done": q.Get("done"), "Problem": q.Get("problem"), "Open": false, "Live": s.cfg.PRI != nil}
	data["Cloud"], data["St"] = "", cloudclient.Status{}
	data["PRI"], data["KindOr"] = s.priView(), firstOr(kind, "service")
	data["IdxSpark"] = map[string]string{}
	if p := s.cfg.PRI; p != nil {
		st := p.Status()
		data["Open"], data["Cloud"], data["St"] = st.Open, st.CloudURL, st
		if st.SignedIn {
			if c := newPriCard(s.priView(), forWhat, firstOr(kind, "service"), ""); c.Score != nil {
				var rows []priIndexRow
				for _, n := range priIndexNames {
					row := priIndexRow{Name: n.Name, About: n.About}
					if v, ok := c.Score.Indices[n.Key]; ok && v.HasData {
						row.Value, row.Has = v.Value, true
					}
					rows = append(rows, row)
				}
				data["Rows"], data["Score"] = rows, c.Score
				data["Card"], data["Spark"] = c, priSpark(c.Score.History)
				if pc := s.targetPRICharts(firstOr(kind, "service"), forWhat); pc != nil {
					data["Charts"] = pc
					data["IdxSpark"] = indexSparks(s.priTargets(), firstOr(kind, "service"), forWhat)
				}
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "pri", data)
}

// priSpark is the score history as polyline points in a 220x48 box.
func priSpark(h []int) string {
	if len(h) < 2 {
		return ""
	}
	var b strings.Builder
	for i, v := range h {
		x := float64(i) * 220 / float64(len(h)-1)
		y := 44 - float64(clampPct(v))*40/100
		fmt.Fprintf(&b, "%.1f,%.1f ", x, y)
	}
	return strings.TrimSpace(b.String())
}

// indexSparks are each index's recent values as sparkline points, by index
// name, for one target ("" for an index with fewer than two points).
func indexSparks(ts []cloudclient.Target, kind, name string) map[string]string {
	k := pri.KindService
	if kind == "repository" {
		k = pri.KindRepo
	}
	out := map[string]string{}
	for _, t := range ts {
		if t.Kind != k || t.Name != name {
			continue
		}
		pts := t.History
		if len(pts) > 40 {
			pts = pts[len(pts)-40:]
		}
		for _, n := range priIndexNames {
			var vs []int
			for _, p := range pts {
				if v, ok := p.Indices[n.Key]; ok {
					vs = append(vs, int(v+0.5))
				}
			}
			out[n.Name] = priSpark(vs)
		}
	}
	return out
}

// priReturnCookie remembers which card started a sign-up, so the person lands
// back on it. The cloud's return address cannot carry a query.
const priReturnCookie = "eng_pri_return"

func (s *server) priTo(forWhat, kind, back, key, msg string) string {
	q := url.Values{}
	if forWhat != "" {
		q.Set("for", forWhat)
	}
	if kind != "" {
		q.Set("kind", kind)
	}
	if back != "" {
		q.Set("back", back)
	}
	if msg != "" {
		q.Set(key, msg)
	}
	return "/pri?" + q.Encode()
}

func (s *server) priStart(w http.ResponseWriter, r *http.Request) {
	forWhat, kind, back := trim(r.FormValue("for"), 200), trim(r.FormValue("kind"), 20), r.FormValue("back")
	if back != "" {
		back = safeNext(back)
	}
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		if wantsJSON(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
			return
		}
		http.Redirect(w, r, s.priTo(forWhat, kind, back, "problem", msg), http.StatusSeeOther)
		return
	}
	addr, err := s.cfg.PRI.Start(r.FormValue("provider"), baseURL(r)+"/pri/callback")
	if err != nil {
		if wantsJSON(r) {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Could not start sign-up: " + err.Error()})
			return
		}
		http.Redirect(w, r, s.priTo(forWhat, kind, back, "problem", "Could not start sign-up: "+err.Error()), http.StatusSeeOther)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: priReturnCookie, Value: url.QueryEscape(s.priTo(forWhat, kind, back, "", "")), Path: "/pri",
		MaxAge: 600, HttpOnly: true, Secure: secureCookie(r), SameSite: http.SameSiteLaxMode})
	s.event("cloud", actor, "started sign-up with "+r.FormValue("provider")+" for the PRI")
	if wantsJSON(r) {
		// A terminal opens the address itself (cloud login).
		writeJSON(w, http.StatusOK, map[string]string{"open": addr})
		return
	}
	// Not a redirect: the console's Content-Security-Policy says form-action
	// 'self', and browsers apply it to the redirect that follows a form post,
	// so a 303 to the cloud would be silently refused. This page moves on by an
	// ordinary navigation instead (a link, with a refresh for convenience).
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = pageTmpl.ExecuteTemplate(w, "priopen", map[string]any{"Product": brand.DisplayName, "Addr": addr, "Provider": map[string]string{"google": "Google", "github": "GitHub"}[r.FormValue("provider")]})
}

// priCallback is where the cloud sends the browser back with a one-time code.
// It needs no console login of its own: the state it carries was made by an
// admin's POST /pri/start, is unguessable and works once, and the code is
// worthless without the verifier that stays in this process.
func (s *server) priCallback(w http.ResponseWriter, r *http.Request) {
	to := "/pri"
	if c, err := r.Cookie(priReturnCookie); err == nil {
		if v, err := url.QueryUnescape(c.Value); err == nil && strings.HasPrefix(v, "/pri") && !strings.HasPrefix(v, "//") {
			to = v
		}
		http.SetCookie(w, &http.Cookie{Name: priReturnCookie, Path: "/pri", MaxAge: -1})
	}
	sep := "?"
	if strings.Contains(to, "?") {
		sep = "&"
	}
	fail := func(msg string) {
		http.Redirect(w, r, to+sep+"problem="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		fail(priSignUpProblem(e))
		return
	}
	if q.Get("state") == "" || q.Get("code") == "" {
		fail("The sign-up did not come back with a code. Start again from the PRI card.")
		return
	}
	if err := s.cfg.PRI.Complete(r.Context(), q.Get("state"), q.Get("code")); err != nil {
		fail("Sign-up failed: " + err.Error())
		return
	}
	email := s.cfg.PRI.Status().Email
	s.event("cloud", "ui", "signed in to Tomosu cloud as "+email+" (PRI unlocked)")
	if t, ok := s.cfg.ProRules.(interface{ Trigger() }); ok {
		t.Trigger() // a Pro account's rules arrive at once
	}
	http.Redirect(w, r, to+sep+"done="+url.QueryEscape("Signed in as "+email+"."), http.StatusSeeOther)
}

// priSignUpProblem turns the cloud's short reason into a sentence.
func priSignUpProblem(code string) string {
	switch code {
	case "access_denied":
		return "Sign-up was cancelled."
	case "no_verified_email":
		return "Your account has no verified email address, so Tomosu cloud cannot create or find your account. Verify an email with the provider and try again."
	case "account_unavailable":
		return "That account is not available. Contact support if you believe this is a mistake."
	}
	return "Tomosu cloud could not finish the sign-up. Try again in a moment."
}

func (s *server) priSignOut(w http.ResponseWriter, r *http.Request) {
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		http.Redirect(w, r, "/pri?problem="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	if err := s.cfg.PRI.SignOut(); err != nil {
		http.Redirect(w, r, "/pri?problem="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	s.event("cloud", actor, "signed out of Tomosu cloud (PRI locked again)")
	http.Redirect(w, r, "/pri?done="+url.QueryEscape("Signed out."), http.StatusSeeOther)
}

// priBackfill scores a repository's saved scans with their own dates, for
// repositories scanned before anyone signed up. The points are marked as
// calculated later; nothing else changes.
func (s *server) priBackfill(w http.ResponseWriter, r *http.Request) {
	back := safeBack(r.FormValue("back"))
	if back == "" {
		back = "/findings"
	}
	say := func(key, msg string) {
		sep := "?"
		if strings.Contains(back, "?") {
			sep = "&"
		}
		http.Redirect(w, r, back+sep+key+"="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok {
		say("problem", msg)
		return
	}
	bf, ok := s.cfg.PRI.(priBackfiller)
	repo := trim(r.FormValue("repo"), 300)
	if !ok || repo == "" {
		say("problem", "Saved scans can't be scored here.")
		return
	}
	n, err := bf.Backfill(r.Context(), repo)
	if err != nil {
		say("problem", "Could not score the saved scans: "+err.Error())
		return
	}
	if n == 0 {
		say("problem", "No saved scans of "+repo+" to score. Rescan it to get a PRI.")
		return
	}
	s.event("cloud", actor, fmt.Sprintf("scored %d saved scan(s) of %s for the PRI", n, repo))
	say("done", fmt.Sprintf("Scored %d saved scan(s) of %s. They show as calculated later.", n, repo))
}

// priPreview shows exactly what the next sync would send: opaque handles and
// numbers. Nothing is sent by looking.
func (s *server) priPreview(w http.ResponseWriter, r *http.Request) {
	p, err := s.cfg.PRI.Preview(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *server) priSync(w http.ResponseWriter, r *http.Request) {
	_, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		http.Redirect(w, r, "/pri?problem="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	s.cfg.PRI.Trigger()
	http.Redirect(w, r, "/pri?done="+url.QueryEscape("Updating the score."), http.StatusSeeOther)
}

func trim(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// The ring: radius 52 (circumference 326.7); the locked preview fills 62%.
const priHTML = `{{define "priring"}}<svg class="priring" viewBox="0 0 120 120" aria-hidden="true"><defs><linearGradient id="prig" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#e5534b"/><stop offset=".5" stop-color="#d4a017"/><stop offset="1" stop-color="#3fa45b"/></linearGradient></defs><circle cx="60" cy="60" r="52" class="pritrack"/><circle cx="60" cy="60" r="52" class="priarc" stroke="url(#prig)" stroke-dasharray="202.6 326.7" transform="rotate(-90 60 60)"/></svg>{{end}}
{{define "priringv"}}<svg class="priring" viewBox="0 0 120 120" aria-hidden="true"><circle cx="60" cy="60" r="52" class="pritrack"/><circle cx="60" cy="60" r="52" class="priarc live" stroke-dasharray="{{.}}" transform="rotate(-90 60 60)"/></svg>{{end}}
{{define "pricard"}}{{if .Score}}<a class="pricard unlocked band-{{lower .Score.Band}}" href="{{.Link}}" title="Production Reliability Index{{with .For}} for {{.}}{{end}}: {{.Score.PRI}} ({{.Score.Band}}), from {{.Score.ActiveIndices}} indices{{if .Score.RulesTotal}} and {{.Score.RulesApplied}} of {{.Score.RulesTotal}} rules that apply to the code{{end}}, {{.Age}}{{with .Pending}}. {{.}}{{end}}">
<div class="pritop"><span class="prititle">PRI{{with .For}} <span class="prifor">{{.}}</span>{{end}}</span><span class="prilock open" aria-label="Unlocked"><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 7.5-1.5"/></svg></span></div>
<div class="priwrap">{{template "priringv" .Dash}}<div class="pricenter"><b>{{.Score.PRI}}</b><span class="priband b-{{lower .Score.Band}}">{{.Score.Band}}</span></div></div>
<div class="pribands"><span class="b-fragile{{if eq .Score.Band "Fragile"}} on{{end}}">Fragile</span><span class="b-good{{if eq .Score.Band "Good"}} on{{end}}">Good</span><span class="b-reliable{{if eq .Score.Band "Reliable"}} on{{end}}">Reliable</span></div>
<span class="pricta">{{.Score.ActiveIndices}} of 8 indices{{if .Score.RulesTotal}} · {{.Score.RulesApplied}} of {{.Score.RulesTotal}} rules{{end}}{{with .Age}} · {{.}}{{end}}</span>{{with .Pending}}<span class="pripending">{{.}}</span>{{end}}</a>
{{else if .Signed}}<a class="pricard pending" href="{{.Link}}" title="Production Reliability Index{{with .For}} for {{.}}{{end}}: signed in, waiting for the first score">
<div class="pritop"><span class="prititle">PRI{{with .For}} <span class="prifor">{{.}}</span>{{end}}</span><span class="prilock open" aria-label="Unlocked"><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 7.5-1.5"/></svg></span></div>
<div class="priwrap">{{template "priringv" "0 326.7"}}<div class="pricenter"><b class="prinone">–</b><span class="priband">{{if .For}}Waiting{{else}}Pick one{{end}}</span></div></div>
<span class="pricta">{{if .For}}The first score appears within a minute{{else}}Choose a repository to see its PRI{{end}}</span></a>
{{else}}<a class="pricard" href="{{.Link}}" title="Production Reliability Index{{with .For}} for {{.}}{{end}}: unlock it with {{product}} cloud">
<div class="pritop"><span class="prititle">PRI{{with .For}} <span class="prifor">{{.}}</span>{{end}}</span><span class="prilock" aria-label="Locked"><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg></span></div>
<div class="priwrap">{{template "priring"}}<div class="pricenter"><b class="priblur" aria-hidden="true">76</b><span class="priband">Locked</span></div></div>
<div class="pribands"><span class="b-fragile">Fragile</span><span class="b-good">Good</span><span class="b-reliable">Reliable</span></div>
<span class="pricta">Unlock with {{product}} cloud →</span></a>{{end}}{{end}}
{{define "primini"}}{{if .Score}}<a class="primini unlocked band-{{lower .Score.Band}}" href="{{.Link}}" title="PRI{{with .For}} for {{.}}{{end}}: {{.Score.PRI}} ({{.Score.Band}})"><svg viewBox="0 0 36 36" aria-hidden="true"><circle cx="18" cy="18" r="14" class="pritrack"/><circle cx="18" cy="18" r="14" class="priarc mini live" stroke-dasharray="{{.MiniDash}}" transform="rotate(-90 18 18)"/></svg><span class="prinum">{{.Score.PRI}}</span></a>
{{else if .Signed}}<a class="primini pending" href="{{.Link}}" title="PRI{{with .For}} for {{.}}{{end}}: waiting for the first score"><svg viewBox="0 0 36 36" aria-hidden="true"><circle cx="18" cy="18" r="14" class="pritrack"/></svg><span class="prinum">–</span></a>
{{else}}<a class="primini" href="{{.Link}}" title="PRI{{with .For}} for {{.}}{{end}} is locked: unlock it with {{product}} cloud"><svg viewBox="0 0 36 36" aria-hidden="true"><circle cx="18" cy="18" r="14" class="pritrack"/><circle cx="18" cy="18" r="14" class="priarc mini" stroke-dasharray="54.5 88" transform="rotate(-90 18 18)"/></svg><span class="priblur" aria-hidden="true">76</span><svg class="minilock" viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg></a>{{end}}{{end}}
{{define "priopen"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="0;url={{.Addr}}">
<title>Signing in · {{.Product}}</title>{{template "style"}}</head><body><main>
<div class="pagehead"><div><h1>Opening {{.Provider}} sign-in…</h1><div class="sub">You are being sent to {{.Product}} cloud to sign in with {{.Provider}}.</div></div></div>
<div class="card"><p>If nothing happens, <a class="btn prigo" href="{{.Addr}}">continue to {{.Provider}}</a>.</p></div>
</main></body></html>{{end}}
{{define "pri"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>PRI · {{.Product}}</title>{{template "style"}}` + chartCSS + `</head><body><main>
{{template "nav" "findings"}}
{{with .Back}}<p><a href="{{.}}">← Back</a></p>{{end}}
<div class="pagehead"><div><h1>Production Reliability Index</h1><div class="sub">One score from 0 to 100 for how reliable a repository or service is, tracked over time.</div></div></div>
{{with .Done}}<div class="banner good">{{.}}</div>{{end}}{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{if and .Live .St.SignedIn}}
{{with .St.LastError}}<div class="banner bad">Could not update the score: {{.}}</div>{{end}}
<div class="pricards">
{{with .Score}}<section class="card pcard"><h3>Score</h3><div class="pcbig"><b>{{.PRI}}</b><span class="pbband b-{{lower .Band}}">{{.Band}}</span></div>
{{if $.Charts}}{{with $.Card.Trend}}<div class="muted pcnote">{{.}} since the previous score</div>{{end}}{{else}}{{with $.Spark}}<svg class="pcspark" viewBox="0 0 220 48" preserveAspectRatio="none" aria-label="Score over time"><polyline points="{{.}}"/></svg><div class="muted pcnote">Last {{len $.Score.History}} scores</div>{{else}}<div class="muted pcnote">The trend appears after the next change.</div>{{end}}{{end}}</section>
<section class="card pcard"><h3>Based on</h3><ul class="pclist"><li><b>{{.ActiveIndices}}</b> of 8 indices with data</li>{{if .RulesTotal}}<li><b>{{.RulesApplied}}</b> of {{.RulesTotal}} rules that apply to this code</li>{{end}}{{if .AcceptedPending}}<li><b>{{.AcceptedPending}}</b> accepted fix{{if ne .AcceptedPending 1}}es{{end}} not merged yet</li>{{end}}</ul>
<p class="muted pcnote">Add OpenTelemetry data to include production signals. {{if not $.St.LastSync.IsZero}}Updated {{when $.St.LastSync}}.{{end}} Only scores are shared, no code: <a href="/api/pri/preview">see what is shared</a>.</p></section>{{end}}
</div>
{{with .Charts}}<h2 class="pch">Over time</h2><div class="dash pritrend"><div class="card chart wide" id="c-pri-score"><h3>Score over time</h3></div></div>
<script id="pri-data" type="application/json">{{.}}</script>{{end}}
{{if .Score}}<h2 class="pch">The indices</h2><div class="pricards idx">{{range .Card.Cells}}<section class="card pcard{{if not .Has}} none{{end}}"><h3>{{.Name}}</h3><div class="pcval">{{.Value}}</div>{{with (index $.IdxSpark .Name)}}<svg class="pcspark idx" viewBox="0 0 220 48" preserveAspectRatio="none" aria-label="{{$.Kind}} index over time"><polyline points="{{.}}"/></svg>{{else}}<i class="pcbar"><s style="width:{{.Pct}}%"></s></i>{{end}}<p class="muted pcnote">{{.About}}</p></section>{{end}}</div>
{{else}}<div class="card"><p class="muted" style="margin:0">{{if .For}}No score for <strong>{{.For}}</strong> yet. It appears once this {{if eq .Kind "repository"}}repository is scanned{{else}}service has data{{end}}.{{else}}Open a repository or service card to see its score.{{end}}</p></div>{{end}}
<h2 class="pch">The three bands</h2><div class="pricards bands">{{range .Bands}}<section class="card pcard"><h3 class="b-{{lower .Name}}">{{.Name}}</h3><p class="muted pcnote">from {{.From}}</p></section>{{end}}</div>
{{else}}
<div class="pricards">
<section class="card pcard wide"><h3>Unlock PRI</h3>
{{if and .Live .St.Expired}}<div class="banner bad">Your sign-in to {{product}} cloud expired. Sign in again to see your score.</div>{{end}}
<p>PRI is free with a {{product}} cloud account. Sign up with Google or GitHub to see the score{{with .For}} for <strong>{{.}}</strong>{{end}} and its trend.</p>
<div class="prisign">{{if and .Live .Open}}<form method="post" action="/pri/start"><input type="hidden" name="format" value="html"><input type="hidden" name="for" value="{{.For}}"><input type="hidden" name="kind" value="{{.Kind}}"><input type="hidden" name="back" value="{{.Back}}">
<button class="btn prigo google" type="submit" name="provider" value="google">Continue with Google</button><button class="btn prigo github" type="submit" name="provider" value="github">Continue with GitHub</button></form>{{else}}<span class="btn prigo google" aria-disabled="true">Continue with Google</span><span class="btn prigo github" aria-disabled="true">Continue with GitHub</span>{{end}}</div>
{{if not (and .Live .Open)}}<p class="muted">Sign-up is not open yet.</p>{{end}}
<p class="muted pcnote">Only scores are shared, no code.</p></section>
{{range .Bands}}<section class="card pcard"><h3 class="b-{{lower .Name}}">{{.Name}}</h3><p class="muted pcnote">from {{.From}}</p></section>{{end}}
</div>
{{end}}
</main></body></html>{{end}}`

// priBack is where the PRI page's Back button goes: the page the card was
// opened from, else the page the browser came from on this engine, else
// Findings. It never falls through to the dashboard, which is not where
// anyone looking at a repository's PRI came from.
func priBack(r *http.Request) string {
	if b := r.URL.Query().Get("back"); b != "" {
		return safeNext(b)
	}
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host && ref.Path != "" && !strings.HasPrefix(ref.Path, "/pri") {
		return safeNext(ref.RequestURI())
	}
	return "/findings"
}
