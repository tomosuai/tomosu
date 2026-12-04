// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The console layout: a left navigation bar with icons, collapsed by default,
// expanding on hover, with a pin to keep it open.
// Every page draws it through the "nav" template, so existing pages keep
// their addresses and gain the bar.

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
)

//go:embed static/*
var static embed.FS

// logoSVG is the product logo (branding.yaml `logo`), drawn in currentColor.
func logoSVG() string {
	b, _ := static.ReadFile("static/logo.svg")
	return string(b)
}

// serveLogo serves the logo in a fixed color, or as a favicon that follows
// the browser's light or dark scheme.
func serveLogo(variant string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		svg := logoSVG()
		switch variant {
		case "light":
			svg = strings.ReplaceAll(svg, "currentColor", "#1d1d1b")
		case "dark":
			svg = strings.ReplaceAll(svg, "currentColor", "#ecebe7")
		case "favicon":
			svg = strings.Replace(svg, ">", "><style>*{color:#1d1d1b}@media (prefers-color-scheme:dark){*{color:#ecebe7}}</style>", 1)
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "max-age=3600")
		_, _ = w.Write([]byte(svg))
	}
}

func serveStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/")
	b, err := static.ReadFile("static/" + name)
	if err != nil || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	switch {
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	}
	if r.URL.Query().Get("v") != "" {
		// Addressed by its content: a changed file gets a new address.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "max-age=300")
	}
	_, _ = w.Write(b)
}

// assetURL is a static file's address with its content's fingerprint, so a
// browser never keeps running an old script after the engine is updated.
func assetURL(name string) string {
	assetMu.Lock()
	defer assetMu.Unlock()
	if v, ok := assetVer[name]; ok {
		return "/static/" + name + "?v=" + v
	}
	b, err := static.ReadFile("static/" + name)
	if err != nil {
		return "/static/" + name
	}
	h := sha256.Sum256(b)
	v := hex.EncodeToString(h[:6])
	assetVer[name] = v
	return "/static/" + name + "?v=" + v
}

var (
	assetMu  sync.Mutex
	assetVer = map[string]string{}
)

type navItem struct {
	Key, Href, Label, Icon, Group string
	// External opens in a new tab (the docs).
	External bool
}

// Icons are 24-unit stroke paths.
var navItems = []navItem{
	{"dashboard", "/dashboard", "Dashboard", `<path d="M4 13h6V4H4zM14 20h6v-9h-6zM4 20h6v-4H4zM14 4v4h6V4z"/>`, "Work", false},
	{"scan", "/scan", "Pre-Merge", `<circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="9" r="2"/><path d="M6 7v10M18 11c0 4-6 3-6 6M16 18l2.5 2.5M20 16.5a3 3 0 1 1-6 0 3 3 0 0 1 6 0z"/>`, "Work", false},
	{"services", "/runtime", "Runtime", `<path d="M3 12h4l3-8 4 16 3-8h4"/>`, "Work", false},
	{"graph", "/graph", "Context graph", `<circle cx="5" cy="6" r="2.2"/><circle cx="19" cy="6" r="2.2"/><circle cx="12" cy="18" r="2.2"/><circle cx="12" cy="9.5" r="1.6"/><path d="M7 6.6l3.6 2.2M17 6.6l-3.6 2.2M12 11.1v4.7"/>`, "Work", false},
	{"findings", "/findings", "Findings", `<path d="M8 7l-5 5 5 5M16 7l5 5-5 5M13.5 4l-3 16"/>`, "Work", false},
	{"rules", "/rules/catalog", "Community Rules", `<path d="M5 4h11l3 3v13H5z"/><path d="M8 10h8M8 14h8M8 18h5"/>`, "Rules", false},
	{"prorules", "/prorules", "Pro Rules", `<path d="M12 3l7 3v5c0 4.5-3 8.2-7 10-4-1.8-7-5.5-7-10V6z"/><path d="M9 12l2 2 4-4"/>`, "Rules", false},
	{"contributions", "/contributions", "Contributions", `<path d="M12 21s-7-4.5-7-10a4 4 0 0 1 7-2.6A4 4 0 0 1 19 11c0 5.5-7 10-7 10z"/>`, "Rules", false},
	{"agent", "/agent", "Agent", `<rect x="5" y="8" width="14" height="11" rx="3"/><path d="M12 4v4M9 13h.01M15 13h.01M9 16h6"/>`, "AI agent", false},
	{"memory", "/memory", "Memory", `<path d="M9 4a3 3 0 0 0-3 3v.5A3 3 0 0 0 4 10v1a3 3 0 0 0 1.5 2.6V15a3 3 0 0 0 3 3H9M15 4a3 3 0 0 1 3 3v.5a3 3 0 0 1 2 2.5v1a3 3 0 0 1-1.5 2.6V15a3 3 0 0 1-3 3H15M9 4v16M15 4v16"/>`, "AI agent", false},
	{"audit", "/audit", "Audit reports", `<path d="M7 3h8l4 4v14H7z"/><path d="M15 3v4h4M10 12h6M10 16h6M4 7v14h3"/>`, "Reports", false},
	{"profile", "/profile", "Profile", `<circle cx="12" cy="8" r="4"/><path d="M4 21c1.5-4 4.5-6 8-6s6.5 2 8 6"/>`, "Setup", false},
	{"integrations", "/integrations", "Connect", `<circle cx="6" cy="6" r="2.5"/><circle cx="18" cy="6" r="2.5"/><circle cx="6" cy="18" r="2.5"/><path d="M6 8.5v7M8.5 6h7M18 8.5c0 6-6 9.5-9.5 9.5"/>`, "Setup", false},
	{"indexes", "/indexes", "Indexes & storage", `<ellipse cx="12" cy="6" rx="7" ry="2.5"/><path d="M5 6v12c0 1.4 3.1 2.5 7 2.5s7-1.1 7-2.5V6M5 12c0 1.4 3.1 2.5 7 2.5s7-1.1 7-2.5"/>`, "Setup", false},
	{"settings", "/settings", "Settings", `<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M4.9 19.1 7 17M17 7l2.1-2.1"/>`, "Setup", false},
	{"health", "/health", "Setup health", `<path d="M4 12h3l2-4 4 8 2-4h5"/><rect x="2.5" y="3.5" width="19" height="17" rx="3"/>`, "Setup", false},
	{"docs", "https://tomosu.ai/docs", "Docs", `<path d="M6 4h9l3 3v13H6z"/><path d="M9 11h6M9 15h6M15 4v3h3"/>`, "Help", true},
}

const layoutCSS = `
.seg{display:inline-flex;border:1px solid var(--line);border-radius:8px;padding:2px;gap:2px;background:var(--bg)}.seg button{background:transparent;border:0;color:var(--muted);padding:6px 12px;border-radius:6px;font-size:13px}
.seg button[aria-checked=true]{background:var(--card);color:var(--fg);font-weight:600;box-shadow:0 1px 2px rgba(0,0,0,.12)}
.scanjobs{position:fixed;right:16px;bottom:16px;width:min(340px,calc(100vw - 32px));max-height:60vh;overflow:auto;background:var(--card);border:1px solid var(--line);border-radius:12px;box-shadow:0 8px 28px rgba(0,0,0,.18);padding:10px 12px;z-index:50;font-size:13px}
.scanjobs .sj-head{display:flex;justify-content:space-between;align-items:center;margin-bottom:6px}.scanjobs .sj-close{background:none;border:0;color:var(--muted);font-size:18px;line-height:1;padding:0 4px;cursor:pointer}
.scanjobs .sj-row{padding:8px 0;border-top:1px solid var(--line)}.scanjobs .sj-row:first-of-type{border-top:0}
.scanjobs .sj-top{display:flex;justify-content:space-between;gap:8px}.scanjobs .sj-name{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-weight:600}.scanjobs .sj-pct{font-variant-numeric:tabular-nums;color:var(--muted)}
.scanjobs .sj-bar{height:6px;border-radius:3px;background:var(--line);margin:6px 0 4px;overflow:hidden}.scanjobs .sj-fill{height:100%;background:var(--accent);transition:width .4s ease}
.scanjobs .ok .sj-fill{background:var(--ok)}.scanjobs .bad .sj-fill{background:var(--bad)}.scanjobs .sj-note{color:var(--muted);overflow-wrap:anywhere}.scanjobs .bad .sj-note{color:var(--bad)}
.ghstatus .ghrow{display:flex;align-items:center;gap:12px;padding:6px 0}.ghstatus .ghrow>div{flex:1}
.ghstatus .ghstep{flex:none;width:24px;height:24px;border-radius:50%;display:inline-flex;align-items:center;justify-content:center;font-size:12px;font-weight:600;border:1.5px solid var(--line);color:var(--muted)}
.ghstatus .ghconnect>summary{display:inline-block;list-style:none;cursor:pointer}.ghstatus .ghconnect>summary::-webkit-details-marker{display:none}
.ghstatus .ghconnect[open]>summary{margin-bottom:12px}
.ghstatus .ghchoices{display:grid;grid-template-columns:repeat(auto-fit,minmax(240px,1fr));gap:12px}
.ghstatus .ghchoice{display:flex;flex-direction:column;gap:8px;padding:12px;border:1px solid var(--line);border-radius:10px;margin:0}
.ghstatus .ghchoice button{align-self:flex-start}.ghstatus .ghchoice input{margin:0}
.ghstatus .ghknown{margin-bottom:12px}.ghstatus .ghknown form{margin:6px 0}
.ghstatus .ghfoot{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;border-top:1px solid var(--line);margin-top:8px;padding-top:8px}
.ghstatus .ghstep.ok{background:var(--accent);border-color:var(--accent);color:#fff;font-size:0}.ghstatus .ghstep.ok::after{content:"✓";font-size:13px}
.side{position:fixed;inset:0 auto 0 0;width:56px;background:var(--card);border-right:1px solid var(--line);z-index:20;overflow:hidden;transition:width .15s ease;display:flex;flex-direction:column}
.side:hover,.side:focus-within,html.pinned .side{width:232px;box-shadow:0 0 0 1px var(--line)}
html.pinned .side{box-shadow:none}
body:has(.side){padding-left:56px}html.pinned body:has(.side){padding-left:232px}
.side .brand{display:flex;align-items:center;gap:12px;padding:14px 14px 10px;color:var(--fg);text-decoration:none;font-weight:650;white-space:nowrap}
.side .brand svg{width:28px;height:28px;flex:none}
.side a.item{display:flex;align-items:center;gap:14px;padding:9px 16px;color:var(--muted);text-decoration:none;white-space:nowrap;font-size:14px;border-left:3px solid transparent}
.side a.item svg{width:20px;height:20px;flex:none;fill:none;stroke:currentColor;stroke-width:1.7;stroke-linecap:round;stroke-linejoin:round}
.side a.item:hover{color:var(--fg);background:var(--bg)}.side a.item.on{color:var(--fg);border-left-color:var(--accent);font-weight:600}
.side .pin{margin-top:auto;display:flex;align-items:center;gap:14px;padding:12px 16px;border:0;background:none;color:var(--muted);cursor:pointer;font:inherit;font-size:13px;white-space:nowrap;border-radius:0}
.side .pin svg{width:20px;height:20px;flex:none;fill:none;stroke:currentColor;stroke-width:1.7}
.side .label{opacity:0;transition:opacity .1s}.side:hover .label,.side:focus-within .label,html.pinned .side .label{opacity:1}
main.wide{max-width:1200px}
.side .grp{height:22px;margin:6px 0 0;padding:0 16px;font-size:11px;text-transform:uppercase;letter-spacing:.06em;color:var(--muted);white-space:nowrap;border-top:1px solid var(--line);padding-top:6px}
.side .grp:first-of-type{border-top:0}.side{overflow-y:auto}
.side .who{margin-top:auto;padding:10px 16px;font-size:13px;color:var(--muted);white-space:nowrap;display:flex;align-items:center;gap:14px}
.side .who a,.side .who button{color:var(--accent);background:none;border:0;padding:0;font:inherit;cursor:pointer;text-decoration:none}
.side .who .dot{width:20px;height:20px;flex:none;border-radius:50%;background:var(--accent);color:var(--on-accent);display:grid;place-items:center;font-size:11px;font-weight:700}
.side .who[hidden]{display:none}.side .who:not([hidden]) + .pin{margin-top:0}
.side .legal{padding:0 16px 10px;font-size:11px;line-height:1.4;color:var(--muted);white-space:normal;width:232px;box-sizing:border-box;flex:none}
.signin-note{font-size:13px;color:var(--muted)}
`

const navHTML = `{{define "nav"}}<script src="{{asset "console.js"}}"></script>
<aside class="side" aria-label="Main menu"><a class="brand" href="/dashboard" title="{{product}}">{{logo}}<span class="label">{{product}}</span></a>
{{$on := .}}{{$g := ""}}{{range navitems}}{{if ne .Group $g}}<div class="grp"><span class="label">{{.Group}}</span></div>{{$g = .Group}}{{end}}<a class="item{{if eq .Key $on}} on{{end}}" href="{{.Href}}" title="{{.Label}}"{{if eq .Key $on}} aria-current="page"{{end}}{{if .External}} target="_blank" rel="noopener"{{end}}><svg viewBox="0 0 24 24" aria-hidden="true">{{icon .Icon}}</svg><span class="label">{{.Label}}</span></a>{{end}}
<div class="who" hidden></div>
<button class="pin" type="button" title="Keep the menu open"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 4h6l-1 6 3 3H7l3-3zM12 13v7"/></svg><span class="label">Keep open</span></button>
<div class="legal"><span class="label">{{attribution}}</span></div>
</aside>{{end}}`
