// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Fix safety in the console. Phase 1 is free: a
// safety timeline on each finding whose fix went into a pull request
// (open → merged → in the code → deployed → kept, or reverted), and a
// "Fixes in flight" panel on the Dashboard. The paid steps — following the
// pull request's checks, watching production after the deploy, acting on a
// regression, automatic revert — are shown as locked, like the PRI card,
// with "Unlock to get this feature" leading to /unlock/fix-safety.

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/fixsafety"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/outcome"
)

// FixSafety is the paid side of fix safety (phase 3): whether the plan
// includes it, Tomosu cloud's verdict on a fix, and the revert pull request.
type FixSafety interface {
	Entitled() bool
	Verdict(findingID string) (fixsafety.Verdict, bool)
	// Revert opens the revert pull request as the person (actor, for the
	// activity log) with their GitHub token.
	Revert(ctx context.Context, findingID, token, actor string) (*fixpr.Record, error)
}

// FixTimelines is the fix safety tracker (*outcome.Tracker).
type FixTimelines interface {
	All() []outcome.Timeline
	Get(findingID string) *outcome.Timeline
}

// unlockFixSafety is the page that explains and unlocks the paid steps.
const unlockFixSafety = "/fix-safety"

func (s *server) fixSafetyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+unlockFixSafety, s.fixSafetyPage)
	if s.cfg.FixSafety != nil {
		mux.HandleFunc("POST /api/findings/{id}/revert", s.revertFix)
	}
	if s.cfg.Fixes != nil {
		mux.HandleFunc("GET /api/fixes/timelines", s.apiTimelines)
		mux.HandleFunc("GET /api/fixes/{id}/timeline", s.apiTimeline)
	}
}

func (s *server) apiTimelines(w http.ResponseWriter, r *http.Request) {
	ts := s.cfg.Fixes.All()
	if ts == nil {
		ts = []outcome.Timeline{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"timelines": ts, "counts": outcome.Count(ts), "paid_steps": "locked"})
}

func (s *server) apiTimeline(w http.ResponseWriter, r *http.Request) {
	tl := s.cfg.Fixes.Get(r.PathValue("id"))
	if tl == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no fix pull request was opened for this finding"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"timeline": tl, "paid_steps": "locked"})
}

// fixSafetyLock is what a locked card needs: where to come back to.
type fixSafetyLock struct {
	Back string
	// What names the locked step on this card.
	What string
}

// Link is the unlock page, returning to Back.
func (l fixSafetyLock) Link() string {
	if l.Back == "" {
		return unlockFixSafety
	}
	return unlockFixSafety + "?" + url.Values{"back": {l.Back}}.Encode()
}

func (s *server) fixSafetyPage(w http.ResponseWriter, r *http.Request) {
	back := safeNext(r.URL.Query().Get("back"))
	data := map[string]any{"Product": brand.DisplayName, "Back": back, "Live": s.cfg.PRI != nil, "Open": false, "St": cloudclient.Status{}}
	if p := s.cfg.PRI; p != nil {
		st := p.Status()
		data["Open"], data["St"] = st.Open, st
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "fixsafety", data)
}

// tlStep is one step of a safety timeline as shown.
type tlStep struct {
	Name   string
	Done   bool
	Bad    bool // reverted, closed
	At     *time.Time
	Detail string
	Locked bool
}

// timelineSteps turns a timeline into the steps the page shows, with the
// paid steps locked in between.
func timelineSteps(tl *outcome.Timeline) []tlStep { return timelineStepsWith(tl, false, nil) }

// timelineStepsWith is timelineSteps with the paid steps unlocked when the
// plan includes fix safety, and Tomosu cloud's verdict on the fix (or nil).
func timelineStepsWith(tl *outcome.Timeline, entitled bool, v *fixsafety.Verdict) []tlStep {
	if tl == nil {
		return nil
	}
	reached := map[string]int{outcome.StageOpen: 0, outcome.StageClosed: 0, outcome.StageMerged: 1, outcome.StagePresent: 2,
		outcome.StageReverted: 2, outcome.StageDeployed: 3, outcome.StageKept: 4}[tl.Stage]
	if tl.Stage == outcome.StageKept && tl.DeployedAt == nil {
		reached = 4
	}
	op := tlStep{Name: "Pull request opened", Done: true, At: &tl.OpenedAt}
	if tl.Number > 0 {
		op.Detail = "#" + itoa(tl.Number)
	}
	checks := tlStep{Name: "Checks followed and repaired", Locked: true}
	if entitled {
		checks = tlStep{Name: "Checks followed and repaired", Detail: "coming in a later version"}
	}
	steps := []tlStep{op, checks}
	if tl.Stage == outcome.StageClosed {
		return append(steps, tlStep{Name: "Closed without merging", Bad: true, At: tl.ClosedAt, Detail: tl.Note})
	}
	steps = append(steps,
		tlStep{Name: "Merged", Done: reached >= 1, At: tl.MergedAt},
		tlStep{Name: "In the code", Done: tl.PresentAt != nil, At: tl.PresentAt, Detail: shortCommit(tl.PresentCommit)})
	if tl.RevertedAt != nil {
		return append(steps, tlStep{Name: "Reverted", Bad: true, At: tl.RevertedAt, Detail: shortCommit(tl.RevertedCommit)})
	}
	dep := tlStep{Name: "Deployed", Done: tl.DeployedAt != nil, At: tl.DeployedAt}
	if len(tl.Services) > 0 {
		dep.Detail = joinMax(tl.Services, 2)
	}
	watch := tlStep{Name: "Production checked after the deploy", Locked: true}
	if entitled {
		watch = tlStep{Name: "Production checked after the deploy"}
		switch {
		case v != nil:
			watch.Done, watch.Bad, watch.At, watch.Detail = v.Verdict != fixsafety.VerdictInsufficient, v.Verdict == fixsafety.VerdictRegressed, &v.At, fixsafety.Words(*v)
		case tl.DeployedAt != nil:
			watch.Detail = "watching production"
		}
	}
	steps = append(steps, dep,
		watch,
		tlStep{Name: "Kept 14 days", Done: tl.KeptAt != nil, At: tl.KeptAt})
	return steps
}

func shortCommit(c string) string {
	if len(c) > 10 {
		return c[:10]
	}
	return c
}

func itoa(n int) string { return strconv.Itoa(n) }

func joinMax(ss []string, n int) string {
	out := ""
	for i, s := range ss {
		if i == n {
			return out + " and " + itoa(len(ss)-n) + " more"
		}
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// safetyView is the finding page's Fix safety card.
type safetyView struct {
	Note  string
	Steps []tlStep
	Lock  fixSafetyLock
	// Regressed is Tomosu cloud's verdict that the fix made production
	// worse, in words; CanRevert offers the revert pull request.
	Regressed string
	CanRevert bool
	FindingID string
}

func (s *server) safety(findingID string) *safetyView {
	if s.cfg.Fixes == nil {
		return nil
	}
	tl := s.cfg.Fixes.Get(findingID)
	if tl == nil {
		return nil
	}
	sv := &safetyView{Note: tl.Note, Lock: fixSafetyLock{Back: "/findings/" + url.PathEscape(findingID), What: "Production checked after the deploy"}, FindingID: findingID}
	var v *fixsafety.Verdict
	entitled := s.cfg.FixSafety != nil && s.cfg.FixSafety.Entitled()
	if entitled {
		if x, ok := s.cfg.FixSafety.Verdict(findingID); ok {
			v = &x
			if x.Verdict == fixsafety.VerdictRegressed {
				sv.Regressed = fixsafety.Words(x)
				sv.CanRevert = tl.MergedAt != nil && tl.RevertedAt == nil && tl.Host == ""
			}
		}
	}
	sv.Steps = timelineStepsWith(tl, entitled, v)
	return sv
}

// flightData is the Dashboard's Fixes in flight panel.
type flightData struct {
	Counts outcome.Counts
	Recent []outcome.Timeline
	// Names are the rules' names by check id, for the rows.
	Names map[string]string
}

func (s *server) flight() *flightData {
	if s.cfg.Fixes == nil {
		return nil
	}
	ts := s.cfg.Fixes.All()
	if len(ts) == 0 {
		return nil
	}
	f := &flightData{Counts: outcome.Count(ts), Names: map[string]string{}}
	if s.cfg.Names != nil {
		_, f.Names = s.cfg.Names()
	}
	for _, t := range ts {
		if len(f.Recent) == 50 {
			break
		}
		f.Recent = append(f.Recent, t)
	}
	return f
}

// flightRow is one Latest fixes row with the fix named by its rule.
type flightRow struct {
	outcome.Timeline
	Name string
}

func newFlightRow(t outcome.Timeline, names map[string]string) flightRow {
	n := names[t.CheckID]
	if n == "" {
		n = finding.FallbackName(finding.Finding{CheckID: t.CheckID})
	}
	return flightRow{Timeline: t, Name: n}
}

// stageLabel is a stage in words.
func stageLabel(stage string) string {
	switch stage {
	case outcome.StageOpen:
		return "PR open"
	case outcome.StageMerged:
		return "Merged"
	case outcome.StagePresent:
		return "In the code"
	case outcome.StageDeployed:
		return "Deployed"
	case outcome.StageKept:
		return "Kept"
	case outcome.StageReverted:
		return "Reverted"
	case outcome.StageClosed:
		return "Closed"
	}
	return stage
}

const fixSafetyHTML = `{{define "lockicon"}}<svg class="minilock" viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg>{{end}}
{{define "lockcard"}}<a class="lockcard" href="{{.Link}}" title="Part of the paid plan: unlock it with {{product}} cloud"><span class="prilock" aria-label="Locked">{{template "lockicon"}}</span><span class="lockbody"><strong>{{.What}}</strong><span class="muted">Following the pull request's checks, watching production after the deploy, and acting on a regression.</span></span><span class="pricta">Unlock to get this feature →</span></a>{{end}}
{{define "safetytl"}}{{with .Regressed}}<div class="banner bad" role="alert"><strong>{{.}}.</strong> The finding is open again.{{if $.CanRevert}}<form method="post" action="/api/findings/{{$.FindingID}}/revert" style="display:inline;margin-left:8px"><input type="hidden" name="format" value="html"><button class="compact" type="submit" data-busy="Opening…">Open a revert pull request</button></form>{{else}} Use the Revert button on the fix's pull request.{{end}}</div>{{end}}<div class="card safetytl"><div class="sthead"><h3>Fix safety</h3><span class="muted">{{.Note}}</span></div><ol class="ststeps">{{range .Steps}}<li class="{{if .Locked}}locked{{else if .Bad}}bad{{else if .Done}}done{{else}}todo{{end}}">{{if .Locked}}<a href="{{$.Lock.Link}}" title="Unlock to get this feature">{{end}}<span class="stdot">{{if .Locked}}{{template "lockicon"}}{{else if .Bad}}!{{else if .Done}}✓{{end}}</span><span class="stname">{{.Name}}</span>{{if .Locked}}<span class="stsub">Unlock to get this feature</span></a>{{else}}<span class="stsub">{{with .At}}{{.Local.Format "Jan 2, 15:04"}}{{end}}{{with .Detail}} · {{.}}{{end}}</span>{{end}}</li>{{end}}</ol></div>{{end}}
{{define "flight"}}<h2>Fixes in flight</h2>
<div class="tiles">
<div class="tile"><b>{{.Counts.Open}}</b><span>pull requests open</span></div>
<div class="tile"><b>{{add .Counts.Merged .Counts.Present}}</b><span>merged, not deployed yet</span></div>
<div class="tile"><b>{{.Counts.Deployed}}</b><span>deployed</span></div>
<div class="tile"><b>{{.Counts.Kept}}</b><span>kept 14 days</span></div>
<div class="tile"><b>{{.Counts.Reverted}}</b><span>reverted</span></div>
</div>
<div class="dash">
<div class="card table"><h3 style="font-size:14px;margin:0 0 8px">Latest fixes</h3><table><tr><th>Fix</th><th>Repository</th><th>Stage</th></tr>
{{range $i, $t := .Recent}}{{if lt $i 5}}{{template "flightrow" (flightrow $t $.Names)}}{{end}}{{end}}</table>{{if gt (len .Recent) 5}}<details class="seeall"><summary>See all {{len .Recent}}</summary><table>{{range $i, $t := .Recent}}{{if ge $i 5}}{{template "flightrow" (flightrow $t $.Names)}}{{end}}{{end}}</table></details>{{end}}</div>
{{template "lockcard" (fixlock "/dashboard" "Production checked after every deploy")}}
</div>{{end}}
{{define "flightrow"}}<tr><td><a href="/findings/{{.FindingID}}">{{.Name}}</a></td><td><span class="code">{{.Repo}}</span>{{if .Number}} #{{.Number}}{{end}}</td><td><span class="stage s-{{.Stage}}">{{stagelabel .Stage}}</span></td></tr>{{end}}
{{define "fixsafety"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Fix safety · {{.Product}}</title>{{template "style"}}</head><body><main>
{{template "nav" "findings"}}
{{with .Back}}<p><a href="{{.}}">← Back</a></p>{{end}}
<div class="pagehead"><div><h1>Fix safety <span class="chip" title="This feature is new: it works, and may change as we learn from early users">Early access</span></h1><div class="sub">After you accept a fix, {{product}} follows it to production and calls you back only when something needs a person.</div></div></div>
<div class="prigrid"><div class="card"><h2 style="margin-top:0">Free</h2><ul class="wticks">
<li>Each fix is checked before its pull request (parses, keeps the function's signature, stops the rule matching)</li>
<li>The pull request merges only after your repository's own checks and reviews</li>
<li>Its timeline: merged, in the code, deployed, kept 14 days, or reverted</li></ul></div>
<div class="card"><h2 style="margin-top:0">{{template "lockicon"}} Unlock to get this feature</h2><ul class="wticks">
<li><strong>Following the pull request:</strong> a failing check is read, the fix repaired once or dropped with the reason</li>
<li><strong>Watching production after the deploy</strong>, continuously: improved, no change or regressed, with how sure</li>
<li><strong>Acting on a regression:</strong> a Slack or email alert, the finding reopened with before and after charts, a revert pull request ready to open</li>
<li><strong>Automatic revert</strong> (opt-in): the revert merges itself once your checks pass</li></ul>
{{if and .Live .St.SignedIn}}<div class="banner">Signed in to {{product}} cloud as <strong>{{.St.Email}}</strong>. Fix safety is part of the paid plan and turns on here when it is added to your account.</div>
{{else}}<p>Sign up for {{product}} cloud with your Google or GitHub account:</p>
<div class="prisign">{{if and .Live .Open}}<form method="post" action="/pri/start"><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="{{if .Back}}{{.Back}}{{else}}/fix-safety{{end}}">
<button class="btn prigo google" type="submit" name="provider" value="google">Continue with Google</button><button class="btn prigo github" type="submit" name="provider" value="github">Continue with GitHub</button></form>{{else}}<span class="btn prigo google" aria-disabled="true">Continue with Google</span><span class="btn prigo github" aria-disabled="true">Continue with GitHub</span>{{end}}</div>
{{if not (and .Live .Open)}}<p class="muted">{{product}} cloud sign-up is not open yet in this build. When it opens, these buttons take you there.</p>{{end}}{{end}}
<p class="muted">No code or names are shared.</p></div></div>
</main></body></html>{{end}}`

const fixSafetyCSS = `.autocontrib{display:flex;align-items:center;justify-content:space-between;gap:16px;flex-wrap:wrap;margin:12px 0 20px}.autocontrib>div{flex:1;min-width:280px}.autoform{display:flex;align-items:center;gap:10px;flex-wrap:wrap}.autoform label{display:flex;flex-direction:column;font-size:12.5px;gap:4px}.autoform input[name=signoff]{min-width:320px}.autoform input[name=credit]{width:150px}
.seemore{display:inline-block;margin:8px 0 0;padding:0;border:0;background:none;color:var(--accent,#2563eb);font:inherit;font-size:13px;font-weight:600;cursor:pointer}.seemore:hover{text-decoration:underline}details.seeall{margin-top:6px}.card.table>details.seeall{padding:4px 18px 12px}details.seeall>summary{cursor:pointer;color:var(--accent,#2563eb);font-size:13px;font-weight:600;list-style:none}details.seeall>summary::-webkit-details-marker{display:none}details.seeall[open]>summary{margin-bottom:6px}

.lockrow{margin:12px 0 4px}
.prigrid ul.wticks{list-style:none;padding-left:0}
a.lockcard{display:flex;align-items:center;gap:14px;padding:14px 16px;border:1px dashed color-mix(in srgb,var(--accent) 45%,var(--line));border-radius:12px;background:color-mix(in srgb,var(--accent) 4%,var(--card));color:inherit;text-decoration:none}
a.lockcard:hover{text-decoration:none;border-style:solid}
.lockbody{display:flex;flex-direction:column;gap:2px;flex:1;min-width:0}.lockbody .muted{font-size:12.5px}
.safetytl{padding:14px 18px}.sthead{display:flex;align-items:baseline;gap:12px;flex-wrap:wrap}.sthead h3{margin:0;font-size:14px}
ol.ststeps{list-style:none;margin:12px 0 2px;padding:0;display:flex;flex-wrap:wrap;gap:8px}
ol.ststeps li{flex:1 1 130px;display:flex;flex-direction:column;gap:3px;padding:10px 12px;border-radius:10px;border:1px solid var(--line);background:var(--card);min-width:120px}
ol.ststeps li a{display:flex;flex-direction:column;gap:3px;color:inherit;text-decoration:none}
.stdot{display:inline-grid;place-items:center;width:20px;height:20px;border-radius:50%;font-size:11px;font-weight:800;background:color-mix(in srgb,var(--muted) 14%,transparent);color:var(--muted)}
ol.ststeps li.done .stdot{background:color-mix(in srgb,var(--ok) 18%,transparent);color:var(--ok)}
ol.ststeps li.bad{border-color:color-mix(in srgb,var(--bad) 45%,var(--line))}ol.ststeps li.bad .stdot{background:color-mix(in srgb,var(--bad) 16%,transparent);color:var(--bad)}
ol.ststeps li.locked{border-style:dashed;background:color-mix(in srgb,var(--accent) 4%,var(--card))}ol.ststeps li.locked .stsub{color:var(--accent);font-weight:600}
ol.ststeps li.todo{opacity:.65}
.stname{font-size:13px;font-weight:620}.stsub{font-size:11.5px;color:var(--muted)}
.stage{font-size:12px;font-weight:620;padding:1px 8px;border-radius:999px;border:1px solid var(--line)}
.stage.s-kept,.stage.s-deployed{color:var(--ok)}.stage.s-reverted,.stage.s-closed{color:var(--bad)}
`

// revertFix opens the revert pull request of a finding's merged fix, as the
// signed-in person (POST /api/findings/{id}/revert).
func (s *server) revertFix(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	html := wantsHTML(r)
	done := func(code int, msg, prURL string) {
		if html {
			q := url.Values{}
			if msg != "" {
				q.Set("problem", msg)
			} else {
				q.Set("reverted", prURL)
			}
			http.Redirect(w, r, "/findings/"+url.PathEscape(id)+"?"+q.Encode(), http.StatusSeeOther)
			return
		}
		if msg != "" {
			writeJSON(w, code, map[string]string{"error": msg})
			return
		}
		writeJSON(w, code, map[string]string{"url": prURL})
	}
	repo := ""
	if s.cfg.Recs != nil {
		if it, err := s.cfg.Recs.Get(r.Context(), id); err == nil && it != nil {
			repo = it.Location.Repo
		}
	}
	actor, msg, ok := s.allow(r, scopeWrite, repo)
	if !ok {
		done(http.StatusUnauthorized, msg, "")
		return
	}
	if s.githubSession(r) == nil {
		done(http.StatusUnauthorized, "sign in with GitHub to open the revert pull request as yourself", "")
		return
	}
	tok, _, err := s.GitHubToken(r.Context(), r)
	if err != nil {
		done(http.StatusUnauthorized, "sign in with GitHub again: "+err.Error(), "")
		return
	}
	rec, err := s.cfg.FixSafety.Revert(r.Context(), id, tok, actor)
	if err != nil {
		done(http.StatusConflict, "no revert pull request was opened: "+err.Error(), "")
		return
	}
	done(http.StatusOK, "", rec.URL)
}
