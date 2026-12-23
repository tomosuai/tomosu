// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// What the findings mean for the system: the scanned repository's
// architecture with its open findings on it, today and with their fixes, and
// what they do to scalability and reliability. The Findings page shows it for
// one repository's branch, above the at-a-glance row. The map comes from the
// scan (package archmap) and its layout from package archview, which the PDF
// report uses too; this file adds the links and draws it on the server, so it
// needs no script.

import (
	"context"
	"net/url"

	"github.com/tomosuai/tomosu/engine/archview"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/ghscan"
)

// archBox is a part and the link that narrows the list to it.
type archBox struct {
	*archview.Box
	Href string
	On   bool
}

// architecture is the whole section.
type architecture struct {
	*archview.View
	Repo, Branch string
	// Rescan is set, and View is not, when the scan was made before maps
	// were kept.
	Rescan      string
	Fixed       bool
	Today       string // links to the two views
	After       string
	Boxes       []archBox
	Part, Clear string // the component chosen, if any
}

// keep reports whether an item is in the component chosen.
func (a *architecture) keep(it book.Item, part string) bool {
	return a == nil || a.Part == "" || a.BoxOf(it.ID) == part
}

// archScan is the newest scan the person may see of the branch on the page:
// the branch asked for, or the repository's only scanned one.
func (s *server) archScan(ctx context.Context, repo, branch string) *ghscan.Scan {
	if repo == "" || s.cfg.Branches == nil {
		return nil
	}
	var found *ghscan.Scan
	for _, x := range s.cfg.Branches.Scans() { // newest first
		if x.Repo != repo || (branch != "" && x.Branch != branch) {
			continue
		}
		if found == nil {
			x := x
			found = &x
		} else if x.Branch != found.Branch {
			return nil // several branches: the person picks one
		}
	}
	if found == nil || !s.canReadScan(ctx, found) {
		return nil
	}
	return found
}

func archHref(base url.Values, set map[string]string) string {
	q := url.Values{}
	for k, v := range base {
		q[k] = v
	}
	for _, k := range []string{"page", "done"} {
		q.Del(k)
	}
	for k, v := range set {
		if v == "" {
			q.Del(k)
		} else {
			q.Set(k, v)
		}
	}
	return "/findings?" + q.Encode() + "#architecture"
}

// buildArchitecture places items on the scan's map. base is the page's query,
// which every link keeps. Nil when there is nothing to show.
func buildArchitecture(sc *ghscan.Scan, items []book.Item, cats map[string]string, base url.Values) *architecture {
	if sc == nil {
		return nil
	}
	a := &architecture{Repo: sc.Repo, Branch: sc.Branch}
	if sc.Architecture == nil {
		if len(items) == 0 {
			return nil
		}
		q := url.Values{"repo": {sc.Repo}, "branch": {sc.Branch}}
		if sc.Visibility == "public" && sc.Host == "" {
			q = url.Values{"public": {sc.Repo}}
		}
		a.Rescan = "/scan?" + q.Encode()
		return a
	}
	a.Fixed = base.Get("arch") == "fixed"
	a.Today, a.After = archHref(base, map[string]string{"arch": ""}), archHref(base, map[string]string{"arch": "fixed"})
	var here []archview.Item
	for _, it := range items {
		if it.Location.Branch == sc.Branch && it.Location.Host == sc.Host {
			here = append(here, archview.Item{Finding: it.Finding, Name: it.Name})
		}
	}
	a.View = archview.Build(sc.Architecture, here, cats, archview.Options{Fixed: a.Fixed, PerTier: 4, Left: 112})
	a.Unplaced += len(items) - len(here)
	part := base.Get("part")
	for _, b := range a.View.Boxes {
		x := archBox{Box: b}
		if b.Count() > 0 {
			next := b.ID
			if part == b.ID {
				x.On, next = true, ""
				a.Part, a.Clear = b.Label, archHref(base, map[string]string{"part": ""})
			}
			x.Href = archHref(base, map[string]string{"part": next})
		}
		a.Boxes = append(a.Boxes, x)
	}
	return a
}

const architectureHTML = `{{define "architecture"}}<style>
.arch{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:16px;margin:12px 0;scroll-margin-top:12px}
.arch h3{margin:0;font-size:15px}.arch .ahead{display:flex;flex-wrap:wrap;gap:8px 16px;align-items:center;justify-content:space-between;margin-bottom:12px}
.arch .ahead h3{margin:0}.arch .aswitch{display:inline-flex;gap:0;margin:0;border:1px solid var(--line);border-radius:8px;overflow:hidden;font-size:13px}
.arch .aswitch a{padding:6px 12px;color:inherit;text-decoration:none}.arch .aswitch a.on{background:var(--accent);color:var(--on-accent);font-weight:600}
.arch .aspects{display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:12px 28px;margin-bottom:14px}
.arch h4{margin:0 0 6px;font-size:13px}.arch ul{margin:0;padding-left:18px;font-size:13px}.arch li{margin-bottom:5px}
.arch li a{color:inherit;text-decoration:none}.arch li a:hover{text-decoration:underline}
.arch .ascroll{overflow-x:auto}.arch svg.amap{display:block;width:100%;min-width:900px;height:auto;font:13px system-ui,sans-serif}
.arch .amap text{fill:var(--fg)}.arch .amap .m{fill:var(--muted);font-size:11.5px}.arch .amap .t{font-weight:600}.arch .amap .c{font-size:12px}
.arch .amap .box{fill:var(--card);stroke:var(--line);stroke-width:1.5}.arch .amap a:hover .box{stroke-width:2.5}
.arch .amap .s-critical .box{stroke:var(--sev-critical)}.arch .amap .s-high .box{stroke:var(--sev-high)}.arch .amap .s-low .box{stroke:var(--sev-low)}
.arch .amap .f-draft .box{stroke:var(--ok)}.arch .amap .f-guide .box{stroke:var(--accent);stroke-dasharray:6 4}.arch .amap .on .box{stroke-width:3.5}
.arch .amap .mk.s-critical{fill:var(--sev-critical)}.arch .amap .mk.s-high{fill:var(--sev-high)}.arch .amap .mk.s-low{fill:var(--sev-low)}
.arch .amap .mk.f-draft{fill:var(--ok)}.arch .amap .mk.f-guide{fill:var(--accent)}
.arch .amap .ln{fill:none;stroke:var(--muted);stroke-width:1.3;opacity:.65}.arch .amap .ln.quiet{opacity:.28}.arch .amap .ln.rail{stroke-dasharray:7 4;opacity:.5}.arch .amap .ln.dot{stroke-dasharray:2 5}
.arch .afoot{font-size:12.5px;color:var(--muted);margin-top:10px}.arch .afoot p{margin:4px 0}
</style>
<section class="arch" id="architecture" aria-label="What this means for your architecture">
{{if .Rescan}}<h3>What this means for your architecture</h3><p class="muted" style="margin:6px 0 0">This scan was made before the architecture was recorded. <a href="{{.Rescan}}">Scan {{.Repo}} at {{.Branch}} again</a> to see a diagram of it with these findings, today and with their fixes.</p>
{{else}}<div class="ahead"><h3>What this means for your architecture</h3>
<nav class="aswitch" aria-label="Architecture view"><a href="{{.Today}}"{{if not .Fixed}} class="on" aria-current="true"{{end}}>Today</a><a href="{{.After}}"{{if .Fixed}} class="on" aria-current="true"{{end}}>With fixes</a></nav></div>
<div class="aspects">{{range .Aspects}}<div><h4>{{.Title}} <span class="muted">· {{.N}} finding{{if ne .N 1}}s{{end}}</span></h4>
{{if .Points}}<ul>{{range .Points}}<li><a href="/findings/{{.Finding}}">{{with .Lead}}<strong>{{.}}</strong>: {{end}}{{.Text}}</a>{{if .Indirect}} <span class="muted">(through releases)</span>{{end}}{{with .Detail}}<div class="muted">{{.}}</div>{{end}}</li>{{end}}</ul>{{else}}<div class="muted" style="font-size:13px">{{.Empty}}</div>{{end}}</div>{{end}}</div>
<div class="ascroll"><svg class="amap" viewBox="0 0 {{.W}} {{.H}}" role="group" aria-label="Architecture of {{.Repo}} at {{.Branch}}, {{if .Fixed}}with fixes{{else}}today{{end}}">
{{range .Lines}}<path class="ln{{if .Inferred}} dot{{end}}{{if .Quiet}} quiet{{end}}{{if .Rail}} rail{{end}}" d="{{.D}}"></path>{{end}}
{{range .Rows}}<text class="m" x="0" y="{{.Y}}">{{.Label}}</text>{{end}}
{{range .Boxes}}{{if .Href}}<a href="{{.Href}}" aria-label="{{.Label}}: {{len .Chips}} kinds of finding. {{if .On}}Show all findings{{else}}Show only its findings{{end}}">{{end}}<g class="{{.Class}}{{if .On}} on{{end}}" transform="translate({{.X}} {{.Y}})">{{with .Title}}<title>{{.}}</title>{{end}}<rect class="box" width="{{.W}}" height="{{.H}}" rx="9"></rect>
<text class="t" x="12" y="21">{{.Label}}</text><text class="m" x="12" y="38">{{.Sub}}</text>
{{range .Chips}}<g><title>{{.Full}}</title><text class="mk {{.Class}}" x="12" y="{{.Y}}">{{.Mark}}</text><text class="c" x="28" y="{{.Y}}">{{.Text}}</text></g>{{end}}
{{if .More}}<text class="m" x="28" y="{{.MoreY}}">{{.More}}</text>{{end}}</g>{{if .Href}}</a>{{end}}{{end}}
</svg></div>
<div class="afoot">{{if .Fixed}}<p><span style="color:var(--ok)">✓</span> {{.Drafted}} with a drafted code change · <span style="color:var(--accent)">◇</span> {{.Guidance}} guidance only, needing your design decision. This is the proposed result once every fix is in; your own build and tests have not run on it yet.</p>{{end}}
<p>{{.Direct}} finding{{if ne .Direct 1}}s{{end}} in code that runs in production{{if .Indirect}} · {{.Indirect}} in build tools and tests, which reach production through releases (the dashed line on the left): they can break or hold back a build, or let a fault ship{{end}}{{if .Unplaced}} · {{.Unplaced}} not tied to a part of this map{{end}}. Select a part to see only its findings.</p>
<p>Worked out from the code of {{.Branch}} when it was scanned{{if .Dotted}}; dotted lines are likely connections the code does not state outright{{end}}. Hosting, load balancers and replicas are not in the code, so they are not shown, and a connection that could not be worked out is missing.{{if .ByModel}} The summary was written by {{product}} Agent from these findings.{{end}}</p></div>
{{if .Part}}<div style="font-size:13px;margin-top:8px"><span class="chip">Part: {{.Part}}</span> <a href="{{.Clear}}">Clear ×</a></div>{{end}}{{end}}</section>{{end}}`
