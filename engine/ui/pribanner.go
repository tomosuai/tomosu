// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"fmt"
	"math"

	"github.com/tomosuai/tomosu/engine/pri"
)

// The PRI banner: one calm strip across the page with the score, its band
// and every index, in place of the round card on Findings and service pages.
// It says what is measured, never more than a few words per index.

// priCell is one index on the banner.
type priCell struct {
	Name, Short, About, Value string
	Pct                       int
	Has                       bool
}

// Cells are the eight indices in display order; those without data show a
// dash and say, on hover, what they need.
func (c priCard) Cells() []priCell {
	out := make([]priCell, 0, len(priIndexNames))
	for _, n := range priIndexNames {
		cell := priCell{Name: n.Name, Short: priShort[n.Key], About: n.About, Value: "—"}
		if cell.Short == "" {
			cell.Short = n.Name
		}
		if c.Score != nil {
			if v, ok := c.Score.Indices[n.Key]; ok && v.HasData {
				pct := int(math.Round(math.Max(0, math.Min(100, v.Value))))
				cell.Has, cell.Pct, cell.Value = true, pct, fmt.Sprintf("%.0f", v.Value)
			}
		}
		out = append(out, cell)
	}
	return out
}

// priShort are the banner's one-word index names (the full name is on hover).
var priShort = map[string]string{pri.FI: "Fragility", pri.GC: "Guardrails", pri.CV: "Volatility", pri.RS: "Runtime", pri.DI: "Drift", "dv": "Deploys", "eei": "Escalation", "ar": "Agents"}

// Trend is the change since the previous score, as "+4" or "-3", or "".
func (c priCard) Trend() string {
	if c.Score == nil || len(c.Score.History) < 2 {
		return ""
	}
	h := c.Score.History
	d := h[len(h)-1] - h[len(h)-2]
	switch {
	case d > 0:
		return fmt.Sprintf("+%d", d)
	case d < 0:
		return fmt.Sprintf("%d", d)
	}
	return ""
}

// TrendUp says the last change raised the score.
func (c priCard) TrendUp() bool { return len(c.Trend()) > 0 && c.Trend()[0] == '+' }

// PendingShort is the banner's quiet note about accepted fixes the score
// already counts.
func (c priCard) PendingShort() string {
	if c.Score == nil || c.Score.AcceptedPending <= 0 {
		return ""
	}
	return fmt.Sprintf("incl. %d accepted, not merged", c.Score.AcceptedPending)
}

const priBannerHTML = `{{define "pribanner"}}{{if .Score}}<section class="pribanner band-{{lower .Score.Band}}" aria-label="Production Reliability Index{{with .For}} for {{.}}{{end}}">
<a class="pbmain" href="{{.Link}}" title="Production Reliability Index{{with .For}} for {{.}}{{end}}: {{.Score.PRI}} ({{.Score.Band}}), from {{.Score.ActiveIndices}} of 8 indices{{if .Score.RulesTotal}} and {{.Score.RulesApplied}} of {{.Score.RulesTotal}} rules that apply to the code{{end}}{{with .Pending}}. {{.}}{{end}}. Open the details."><span class="pbt">PRI</span>{{with .For}}<span class="pbfor">{{.}}</span>{{end}}<span class="pbscore"><b>{{.Score.PRI}}</b><span class="pbband b-{{lower .Score.Band}}">{{.Score.Band}}</span>{{with .Trend}}<span class="pbtrend{{if $.TrendUp}} up{{end}}" title="since the previous score">{{.}}</span>{{end}}</span></a>
<div class="pbidx">{{range .Cells}}<div class="pbi{{if not .Has}} none{{end}}" title="{{.Name}}: {{.About}}"><span class="pbn">{{.Short}}</span><span class="pbv">{{.Value}}</span><i aria-hidden="true"><s style="width:{{.Pct}}%"></s></i></div>{{end}}</div>
<div class="pbmeta">{{with .Age}}<span>{{.}}</span>{{end}}{{with .PendingShort}}<span>{{.}}</span>{{end}}<a href="{{.Link}}">Details →</a></div>
</section>{{else if .Signed}}<section class="pribanner pending" aria-label="Production Reliability Index">
<a class="pbmain" href="{{.Link}}"><span class="pbt">PRI</span>{{with .For}}<span class="pbfor">{{.}}</span>{{end}}<span class="pbscore"><b class="pbnone">–</b></span></a>
<div class="pbmsg">{{if not .For}}Choose a repository to see its PRI.{{else if .Synced}}<strong>PRI unavailable for this repository.</strong> Its scans are from before you signed up. Rescan it to get a score{{if .CanBackfill}}, or score its saved scans{{end}}.{{else}}The first score appears within a minute.{{end}}</div>
{{if and .For .Synced}}<div class="pbact">{{if eq .Kind "repository"}}<a class="btn secondary compact" href="/scan?repo={{.For}}">Rescan</a>{{end}}{{if .CanBackfill}}<form method="post" action="/pri/backfill" class="inline"><input type="hidden" name="repo" value="{{.For}}"><input type="hidden" name="back" value="{{.Back}}"><button class="secondary compact" type="submit" title="Score the saved scans of this repository with their original dates; they show as calculated later">Score past scans</button></form>{{end}}</div>{{end}}
</section>{{else}}<section class="pribanner locked" aria-label="Production Reliability Index (locked)">
<a class="pbmain" href="{{.Link}}"><span class="pbt">PRI</span>{{with .For}}<span class="pbfor">{{.}}</span>{{end}}<span class="pbscore"><b class="priblur" aria-hidden="true">76</b>{{template "lockicon"}}</span></a>
<div class="pbidx" aria-hidden="true">{{range .Cells}}<div class="pbi none"><span class="pbn">{{.Short}}</span><span class="pbv priblur">62</span><i><s style="width:62%"></s></i></div>{{end}}</div>
<div class="pbmeta"><a href="{{.Link}}">See your score with {{product}} cloud →</a></div>
</section>{{end}}{{end}}`

const priBannerCSS = `.pribanner{display:flex;align-items:stretch;gap:0;margin:0 0 16px;border:1px solid var(--line);border-radius:12px;background:var(--card);overflow:hidden;flex-wrap:wrap}
.pribanner .pbmain{display:flex;flex-direction:column;justify-content:center;gap:2px;padding:12px 18px;min-width:150px;border-right:1px solid var(--line);color:inherit;text-decoration:none}
.pribanner .pbmain:hover{background:color-mix(in srgb,var(--fg) 4%,transparent);text-decoration:none}
.pbt{font-size:11px;font-weight:700;letter-spacing:.08em;color:var(--muted)}.pbfor{font-size:12.5px;color:var(--muted);max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.pbscore{display:flex;align-items:baseline;gap:8px}.pbscore b{font-size:28px;line-height:1.1}.pbnone{color:var(--muted)}
.pbband{font-size:12px;font-weight:700}.pbband.b-fragile{color:var(--bad)}.pbband.b-good{color:var(--warn)}.pbband.b-reliable{color:var(--ok)}
.pbtrend{font-size:12px;font-weight:600;color:var(--muted)}.pbtrend.up{color:var(--ok)}
.pbidx{display:grid;grid-template-columns:repeat(8,minmax(0,1fr));flex:1;min-width:0}
.pbi{padding:10px 10px;border-right:1px solid var(--line);display:flex;flex-direction:column;justify-content:center;gap:3px;min-width:0}
.pbn{font-size:11.5px;color:var(--muted);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.pbv{font-size:16px;font-weight:700}
.pbi i{display:block;height:4px;border-radius:2px;background:var(--line);overflow:hidden}.pbi s{display:block;height:100%;background:var(--accent);opacity:.7}
.pbi.none .pbv{color:var(--muted);font-weight:500}.pbi.none s{background:transparent}
.pbmeta{display:flex;flex-direction:column;justify-content:center;gap:3px;padding:10px 16px;font-size:12px;color:var(--muted);min-width:150px}
.pbmeta a{font-weight:600}
.pbmsg{flex:1;align-self:center;padding:12px 16px;font-size:13.5px;color:var(--muted);min-width:220px}.pbmsg strong{color:var(--fg);margin-right:4px}
.pbact{display:flex;align-items:center;gap:8px;padding:10px 16px}
.pribanner.locked .pbi .pbv{filter:blur(4px)}
.pricards{display:grid;grid-template-columns:repeat(auto-fill,minmax(240px,1fr));gap:14px;margin-bottom:18px}.pricards.idx{grid-template-columns:repeat(auto-fill,minmax(200px,1fr))}
.pcard{margin:0;display:flex;flex-direction:column;gap:6px}.pcard.wide{grid-column:span 2}.pcard h3{margin:0;font-size:14px}.pcnote{font-size:12.5px;margin:0}
.pcbig{display:flex;align-items:baseline;gap:10px}.pcbig b{font-size:40px;line-height:1}
.pcspark{width:100%;height:48px}.pcspark polyline{fill:none;stroke:var(--accent);stroke-width:2;vector-effect:non-scaling-stroke}
.pclist{margin:0;padding:0;list-style:none;font-size:13.5px}.pclist li{padding:3px 0}
.pcval{font-size:26px;font-weight:700}.pcard.none .pcval{color:var(--muted);font-weight:500}
.pcbar{display:block;height:5px;border-radius:3px;background:var(--line);overflow:hidden}.pcbar s{display:block;height:100%;background:var(--accent);opacity:.75}
.pch{font-size:16px;margin:8px 0 10px}.pcard h3.b-fragile{color:var(--bad)}.pcard h3.b-good{color:var(--warn)}.pcard h3.b-reliable{color:var(--ok)}
@media (max-width:700px){.pcard.wide{grid-column:auto}}
@media (max-width:1100px){.pbidx{grid-template-columns:repeat(4,minmax(0,1fr))}.pbi{border-bottom:1px solid var(--line)}}
@media (max-width:760px){.pribanner .pbmain{border-right:0;border-bottom:1px solid var(--line);width:100%}.pbidx{flex-basis:100%}.pbmeta{width:100%}}
`
