package ui

// The PRI card: a locked preview of the Production Reliability Index on
// the Findings page (for the chosen repository), on each service page and
// as a column on Runtime. PRI is served by Tomosu cloud to people who sign
// up with Google or GitHub (CLAUDE.md §7); until then the card shows a
// partly filled ring with a blurred sample score, the three bands, and the
// way to unlock it. The preview never shows a real score: there is none
// in the engine. Nothing is sent anywhere until the person signs up.

import (
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// priBands are the three PRI bands, worst first, with their lower bounds.
var priBands = []struct {
	Name string
	From int
}{{"Fragile", 0}, {"Good", 50}, {"Reliable", 75}}

// cloudURL is where Tomosu cloud is; TOMOSU_CLOUD_URL overrides the build's.
func cloudURL() string {
	if u := strings.TrimRight(os.Getenv(brand.Env("CLOUD_URL")), "/"); u != "" {
		return u
	}
	return strings.TrimRight(brand.CloudURL, "/")
}

// cloudOpen reports whether a real Tomosu cloud address is set (the
// build's placeholder ends in .invalid).
func cloudOpen() bool {
	u, err := url.Parse(cloudURL())
	return err == nil && u.Host != "" && !strings.HasSuffix(u.Hostname(), ".invalid")
}

// priSignup is the sign-up address for a provider, returning to this
// engine's PRI page.
func priSignup(r *http.Request, provider string) string {
	q := url.Values{"provider": {provider}, "product": {"pri"}, "return": {baseURL(r) + "/pri?signed_up=1"}}
	return cloudURL() + "/signup?" + q.Encode()
}

func (s *server) priRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /pri", s.priPage)
}

func (s *server) priPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	data := map[string]any{"Product": brand.DisplayName, "Bands": priBands, "Open": cloudOpen(), "Cloud": cloudURL(),
		"Google": priSignup(r, "google"), "GitHub": priSignup(r, "github"), "For": q.Get("for"), "Back": priBack(r),
		"SignedUp": q.Get("signed_up") != ""}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "pri", data)
}

// priCard is what a PRI card needs: what it is for, and where to return.
type priCard struct {
	For  string // "demo/shop", "prod / shop-api"
	Kind string // repository, service
	Back string
}

// priLink is the PRI page for a card.
func (c priCard) Link() string {
	q := url.Values{}
	if c.For != "" {
		q.Set("for", c.For)
	}
	if c.Back != "" {
		q.Set("back", c.Back)
	}
	if len(q) == 0 {
		return "/pri"
	}
	return "/pri?" + q.Encode()
}

// The ring: radius 52 (circumference 326.7); the preview fills 62%.
const priHTML = `{{define "priring"}}<svg class="priring" viewBox="0 0 120 120" aria-hidden="true"><defs><linearGradient id="prig" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#e5534b"/><stop offset=".5" stop-color="#d4a017"/><stop offset="1" stop-color="#3fa45b"/></linearGradient></defs><circle cx="60" cy="60" r="52" class="pritrack"/><circle cx="60" cy="60" r="52" class="priarc" stroke="url(#prig)" stroke-dasharray="202.6 326.7" transform="rotate(-90 60 60)"/></svg>{{end}}
{{define "pricard"}}<a class="pricard" href="{{.Link}}" title="Production Reliability Index{{with .For}} for {{.}}{{end}}: unlock it with {{product}} cloud">
<div class="pritop"><span class="prititle">PRI{{with .For}} <span class="prifor">{{.}}</span>{{end}}</span><span class="prilock" aria-label="Locked"><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg></span></div>
<div class="priwrap">{{template "priring"}}<div class="pricenter"><b class="priblur" aria-hidden="true">76</b><span class="priband">Locked</span></div></div>
<div class="pribands"><span class="b-fragile">Fragile</span><span class="b-good">Good</span><span class="b-reliable">Reliable</span></div>
<span class="pricta">Unlock with {{product}} cloud →</span></a>{{end}}
{{define "primini"}}<a class="primini" href="{{.Link}}" title="PRI{{with .For}} for {{.}}{{end}} is locked: unlock it with {{product}} cloud"><svg viewBox="0 0 36 36" aria-hidden="true"><circle cx="18" cy="18" r="14" class="pritrack"/><circle cx="18" cy="18" r="14" class="priarc mini" stroke-dasharray="54.5 88" transform="rotate(-90 18 18)"/></svg><span class="priblur" aria-hidden="true">76</span><svg class="minilock" viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg></a>{{end}}
{{define "pri"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>PRI · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "findings"}}
{{with .Back}}<p><a href="{{.}}">← Back</a></p>{{end}}
<div class="pagehead"><div><h1>Production Reliability Index</h1><div class="sub">One score from 0 to 100 for how reliable a repository or service is in production, tracked over time, with what to review first. It is served by {{product}} cloud.</div></div></div>
{{if .SignedUp}}<div class="banner good">Thanks for signing up. Your scores appear here once {{product}} cloud has your engine's first measurements.</div>{{end}}
<div class="prigrid"><div class="card pricardbig">{{template "pricard" (pricard .For "" "")}}</div>
<div class="card"><h2 style="margin-top:0">Unlock PRI</h2>
<p>PRI is part of the paid plans. Sign up for {{product}} cloud with your Google account or your GitHub account; this engine then shows the score{{with .For}} for <strong>{{.}}</strong>{{end}} and its trend.</p>
<div class="prisign">{{if .Open}}<a class="btn prigo google" href="{{.Google}}">Continue with Google</a><a class="btn prigo github" href="{{.GitHub}}">Continue with GitHub</a>{{else}}<span class="btn prigo google" aria-disabled="true">Continue with Google</span><span class="btn prigo github" aria-disabled="true">Continue with GitHub</span>{{end}}</div>
{{if not .Open}}<p class="muted">{{product}} cloud sign-up is not open yet in this build. When it opens, these buttons take you there.</p>{{end}}
<h3>The three bands</h3><ul class="pribandlist">{{range .Bands}}<li class="b-{{lower .Name}}"><b>{{.Name}}</b> from {{.From}}</li>{{end}}</ul>
<h3>What is sent</h3><p class="muted">Only numbers per index, keyed by codes; names of repositories, services and files stay in this engine. Never code. Without signing up, nothing is sent.</p></div></div>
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
