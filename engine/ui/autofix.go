package ui

// Auto Fix on the Findings page. For the chosen repository, Tomosu Agent
// decides every open finding — accept, reject with a reason, or leave for
// a person — and shows the plan with a confidence score and a reason for
// each. One click applies it: that click is the person's explicit Accept
// (CLAUDE.md §6.4c). Accepted fixes then go into one pull request for the
// repository, opened as the person, which merges only once the
// repository's own checks pass. The ✓ and ✗ on each finding stay as they
// were.
//
// With the customer's own model switched on, the agent reviews the
// findings and may change the score's decision within the guardrails of
// package autofix. Without a model, or when it fails, the plan comes from
// the confidence scores alone and says so.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/autofix"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
)

const (
	// planTTL is how long a plan can be applied after it was made.
	planTTL = time.Hour
	// triageBatch is how many findings go in one request to the model.
	triageBatch = 15
	// triageMax is the most findings the agent reviews in one plan; the
	// rest are decided by their scores.
	triageMax = 90
	// triageBudget is the time the agent gets for a whole plan.
	triageBudget = 2 * time.Minute
)

// autofixPlan is one plan, kept in memory until applied or expired.
type autofixPlan struct {
	ID    string
	Repo  string
	Actor string
	At    time.Time
	Rows  []planRow
	Sum   autofix.Summary
	// Agent names the model that reviewed the plan, "" when none did.
	Agent string
	// AgentNote says why the agent did not review some or all findings.
	AgentNote string
	Reviewed  int
	Requests  int
	Applied   bool
}

// planRow is one decision and its finding.
type planRow struct {
	autofix.Decision
	Item book.Item
}

type planStore struct {
	mu sync.Mutex
	m  map[string]*autofixPlan
}

func (p *planStore) put(pl *autofixPlan) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]*autofixPlan{}
	}
	for id, old := range p.m {
		if time.Since(old.At) > planTTL {
			delete(p.m, id)
		}
	}
	p.m[pl.ID] = pl
}

func (p *planStore) get(id string) *autofixPlan {
	p.mu.Lock()
	defer p.mu.Unlock()
	pl := p.m[id]
	if pl == nil || time.Since(pl.At) > planTTL {
		return nil
	}
	return pl
}

func newPlanID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *server) autofixRoutes(mux *http.ServeMux) {
	if s.cfg.Recs == nil {
		return
	}
	mux.HandleFunc("POST /findings/autofix", s.autofixStart)
	mux.HandleFunc("GET /findings/autofix/{id}", s.autofixPage)
	mux.HandleFunc("POST /api/findings/autofix", s.autofixStart)
	mux.HandleFunc("POST /api/findings/autofix/{id}/apply", s.autofixApply)
}

// histories is what the team decided before, per rule.
func (s *server) histories(ctx context.Context) map[string]autofix.History {
	out := map[string]autofix.History{}
	for _, view := range []string{"accepted", "rejected"} {
		items, _ := s.cfg.Recs.List(ctx, book.Filter{View: view})
		for _, it := range items {
			if it.Reaction == nil {
				continue
			}
			h := out[it.CheckID]
			switch it.Reaction.Reaction {
			case graph.ReactionAccepted:
				h.Accepted++
			case graph.ReactionRejected:
				h.Rejected++
				if h.Reasons == nil {
					h.Reasons = map[string]int{}
				}
				h.Reasons[firstOr(it.Reaction.Reason, "other")]++
			}
			out[it.CheckID] = h
		}
	}
	return out
}

// agentModel is the customer's model when model assist is on.
func (s *server) agentModel() (models.Config, bool) {
	if s.cfg.AutoFixModel == nil {
		return models.Config{}, false
	}
	return s.cfg.AutoFixModel()
}

// autofixStart makes a plan for one repository and shows it.
func (s *server) autofixStart(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.FormValue("repo"))
	back := "/findings"
	if repo != "" {
		back = "/findings?repo=" + url.QueryEscape(repo)
	}
	if repo == "" {
		redirectOr(w, r, back, http.StatusBadRequest, "choose a repository first: Auto Fix works on one repository at a time", nil)
		return
	}
	actor, msg, ok := s.allow(r, scopeWrite, repo)
	if !ok {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	pl := s.makePlan(r.Context(), repo, actor)
	s.plans.put(pl)
	s.event("auto fix", actor, fmt.Sprintf("%s planned %d to accept, %d to reject, %d to leave in %s", finding.Agent(), pl.Sum.Accept, pl.Sum.Reject, pl.Sum.Leave, repo))
	if !wantsHTML(r) {
		writeJSON(w, http.StatusOK, map[string]any{"plan": pl.ID, "repo": repo, "summary": pl.Sum, "decisions": decisionsOf(pl), "agent": pl.Agent, "agent_note": pl.AgentNote})
		return
	}
	http.Redirect(w, r, "/findings/autofix/"+pl.ID, http.StatusSeeOther)
}

func decisionsOf(pl *autofixPlan) []autofix.Decision {
	out := make([]autofix.Decision, len(pl.Rows))
	for i, row := range pl.Rows {
		out[i] = row.Decision
	}
	return out
}

// makePlan scores every open finding of the repository, asks the agent
// when model assist is on, and applies the guardrails.
func (s *server) makePlan(ctx context.Context, repo, actor string) *autofixPlan {
	pl := &autofixPlan{ID: newPlanID(), Repo: repo, Actor: actor, At: time.Now()}
	items, _ := s.cfg.Recs.List(ctx, book.Filter{View: "open"})
	hist := s.histories(ctx)
	var open []book.Item
	for _, it := range items {
		if it.Location.Repo == repo && it.Reaction == nil {
			open = append(open, it)
		}
	}
	p := autofix.DefaultPolicy
	for _, it := range open {
		c := autofix.Score(it.Finding, hist[it.CheckID])
		pl.Rows = append(pl.Rows, planRow{Decision: autofix.ByScore(it.Finding, c, hist[it.CheckID], p), Item: it})
	}
	if mc, on := s.agentModel(); on && len(pl.Rows) > 0 {
		s.agentReview(ctx, pl, mc, hist, p)
	} else if len(pl.Rows) > 0 {
		pl.AgentNote = finding.Agent() + " is off, so this plan comes from the confidence scores alone. Turn it on in Settings to have it review each finding."
	}
	ds := decisionsOf(pl)
	autofix.Order(ds)
	byID := map[string]book.Item{}
	for _, row := range pl.Rows {
		byID[row.FindingID] = row.Item
	}
	pl.Rows = pl.Rows[:0]
	for _, d := range ds {
		pl.Rows = append(pl.Rows, planRow{Decision: d, Item: byID[d.FindingID]})
	}
	pl.Sum = autofix.Summarize(ds)
	return pl
}

// agentReview asks the model about each finding, in batches, within one
// time budget. A failure leaves the score's decisions in place.
func (s *server) agentReview(ctx context.Context, pl *autofixPlan, mc models.Config, hist map[string]autofix.History, p autofix.Policy) {
	ctx, cancel := context.WithTimeout(ctx, triageBudget)
	defer cancel()
	pl.Agent = mc.Name()
	n := min(len(pl.Rows), triageMax)
	var failed error
	for start := 0; start < n; start += triageBatch {
		end := min(start+triageBatch, n)
		in := models.TriageInput{Repo: pl.Repo, Reasons: graph.RejectReasons}
		for i := start; i < end; i++ {
			in.Cases = append(in.Cases, triageCase(i-start+1, pl.Rows[i], hist))
		}
		calls, err := models.Triage(ctx, mc, in, nil)
		pl.Requests++
		if err != nil {
			failed = err
			break
		}
		for i := start; i < end; i++ {
			call, ok := calls[i-start+1]
			if !ok {
				continue
			}
			row := &pl.Rows[i]
			row.Decision = autofix.Guard(row.Item.Finding, row.Decision, autofix.AgentCall{Action: call.Decision, Reason: call.Reason, RejectAs: call.RejectAs}, graph.ValidReason, p)
			pl.Reviewed++
		}
	}
	switch {
	case failed != nil && pl.Reviewed == 0:
		pl.AgentNote = finding.Agent() + " could not be reached (" + failed.Error() + "), so this plan comes from the confidence scores alone."
	case failed != nil:
		pl.AgentNote = fmt.Sprintf("%s reviewed %d of %d findings before it stopped (%s); the rest are decided by their scores.", finding.Agent(), pl.Reviewed, len(pl.Rows), failed.Error())
	case len(pl.Rows) > n:
		pl.AgentNote = fmt.Sprintf("%s reviewed the %d most urgent findings; the other %d are decided by their scores.", finding.Agent(), n, len(pl.Rows)-n)
	}
}

// triageCase is what the agent is told about one finding. It never holds
// the rule's detection logic or weight.
func triageCase(id int, row planRow, hist map[string]autofix.History) models.TriageCase {
	it := row.Item
	c := models.TriageCase{ID: id, Rule: firstOr(it.Name, it.CheckID), Risk: it.Risk, Origin: it.Origin.Label(), Confidence: row.Confidence.Explain()}
	switch {
	case it.Fix.DropIn():
		c.FixKind, c.Patch = "drop-in change from the rule's template, checked by the engine", it.Fix.Patch
	case it.Fix.HasChange():
		c.FixKind, c.Patch = "change drafted by "+finding.Agent()+", checked by the engine", it.Fix.Patch
	case it.Fix != nil:
		c.FixKind, c.Guidance = "guidance only, no code change", it.Fix.Guidance
	default:
		c.FixKind = "none yet"
	}
	if it.Fix != nil {
		c.BehaviorNote = it.Fix.BehaviorNote
	}
	if m := it.Model; m != nil && m.Verdict != "" {
		c.Verdict = m.Verdict
		if m.Reason != "" {
			c.Verdict += ": " + m.Reason
		}
	}
	for i, e := range it.Evidence {
		if i == 3 {
			break
		}
		c.Production = append(c.Production, strings.TrimSpace(e.Summary+" "+e.Window))
	}
	if h := hist[it.CheckID]; h.Decided() > 0 {
		c.History = fmt.Sprintf("accepted %d, rejected %d", h.Accepted, h.Rejected)
		if r := h.TopReason(); r != "" {
			c.History += ", most often rejected as " + r
		}
	}
	return c
}

func (s *server) autofixPage(w http.ResponseWriter, r *http.Request) {
	pl := s.plans.get(r.PathValue("id"))
	if pl == nil {
		http.Redirect(w, r, "/findings?problem="+url.QueryEscape("That Auto Fix plan has expired; run Auto Fix again."), http.StatusSeeOther)
		return
	}
	data := map[string]any{"Product": brand.DisplayName, "Plan": pl, "GitHubOn": s.app() != nil, "SignedIn": s.githubSession(r) != nil,
		"Problem": r.URL.Query().Get("problem"), "Policy": autofix.DefaultPolicy}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "autofix", data)
}

// autofixApply applies the decisions the person kept ticked.
func (s *server) autofixApply(w http.ResponseWriter, r *http.Request) {
	pl := s.plans.get(r.PathValue("id"))
	if pl == nil {
		redirectOr(w, r, "/findings", http.StatusNotFound, "that Auto Fix plan has expired; run Auto Fix again", nil)
		return
	}
	self := "/findings/autofix/" + pl.ID
	actor, msg, ok := s.allow(r, scopeWrite, pl.Repo)
	if !ok {
		redirectOr(w, r, self, http.StatusUnauthorized, msg, nil)
		return
	}
	if pl.Applied {
		redirectOr(w, r, self, http.StatusConflict, "this plan was applied already", nil)
		return
	}
	_ = r.ParseForm()
	keep := map[string]bool{}
	for _, id := range r.Form["pick"] {
		keep[id] = true
	}
	source := "agent"
	if wantsHTML(r) {
		source = "ui:agent"
	}
	if actor != "machine key" {
		source += ":" + actor
	}
	var accepted, rejected, skipped int
	var problems []string
	for _, row := range pl.Rows {
		if !keep[row.FindingID] || row.Action == autofix.Leave {
			continue
		}
		cur, err := s.cfg.Recs.Get(r.Context(), row.FindingID)
		if err != nil || cur == nil || cur.Reaction != nil {
			skipped++ // decided meanwhile, or gone
			continue
		}
		note := "Auto Fix plan " + pl.ID + " (" + row.By + "): " + row.Reason
		if len(note) > 500 {
			note = note[:500]
		}
		reaction, reason := graph.ReactionAccepted, ""
		if row.Action == autofix.Reject {
			reaction, reason = graph.ReactionRejected, row.RejectAs
		}
		if _, err := s.cfg.Recs.React(r.Context(), row.FindingID, reaction, reason, note, source); err != nil {
			problems = append(problems, row.FindingID+": "+err.Error())
			continue
		}
		if reaction == graph.ReactionAccepted {
			accepted++
		} else {
			rejected++
		}
	}
	pl.Applied = true
	s.event("auto fix", actor, fmt.Sprintf("applied the plan for %s: %d accepted, %d rejected", pl.Repo, accepted, rejected))
	q := url.Values{"repo": {pl.Repo}, "done": {"autofix"}, "na": {strconv.Itoa(accepted)}, "nr": {strconv.Itoa(rejected)}}
	if skipped > 0 {
		q.Set("skipped", strconv.Itoa(skipped))
	}
	if len(problems) > 0 {
		q.Set("problem", "Some decisions were not recorded: "+strings.Join(problems, "; "))
	}
	// One pull request for everything accepted, opened as the person.
	var prURL, prNote string
	if accepted > 0 && s.cfg.FixPRs != nil && s.app() != nil {
		if s.githubSession(r) == nil {
			prNote = "Sign in with GitHub to open the pull request for them."
		} else if items := s.pendingPRs(r)[pl.Repo]; len(items) > 0 {
			tok, user, err := s.GitHubToken(r.Context(), r)
			if err == nil {
				res, perr := s.cfg.FixPRs.OpenBatch(r.Context(), items, tok, user.Login, func(id string) string { return baseURL(r) + "/findings/" + url.PathEscape(id) })
				if perr == nil {
					prURL = res.PR.URL
					s.event("fix pull request", user.Login, "opened one pull request for "+strconv.Itoa(len(res.Records))+" accepted fixes in "+pl.Repo+" (Auto Fix)")
				} else {
					prNote = "The pull request did not open: " + perr.Error()
				}
			} else {
				prNote = "Sign in with GitHub again to open the pull request: " + err.Error()
			}
		}
	}
	if prURL != "" {
		q.Set("pr", prURL)
	}
	if prNote != "" {
		q.Set("prnote", prNote)
	}
	if !wantsHTML(r) {
		writeJSON(w, http.StatusOK, map[string]any{"accepted": accepted, "rejected": rejected, "skipped": skipped, "pull_request": prURL, "note": prNote, "problems": problems})
		return
	}
	http.Redirect(w, r, "/findings?"+q.Encode(), http.StatusSeeOther)
}

// withConfidence puts a confidence score on every open row of the cards.
func withConfidence(cards []ruleCard, hist map[string]autofix.History) {
	set := func(rows []cardRow) {
		for i := range rows {
			if rows[i].Reaction != nil {
				continue
			}
			c := autofix.Score(rows[i].Finding, hist[rows[i].CheckID])
			rows[i].Conf = &c
		}
	}
	for i := range cards {
		set(cards[i].Rows)
		set(cards[i].More)
	}
}

const autofixHTML = `{{define "confpill"}}{{with .}}<span class="confpill {{.Band}}" title="{{.Explain}}">{{.Percent}}%</span>{{end}}{{end}}
{{define "autofixbtn"}}<form method="post" action="/findings/autofix" class="inline autofix"><input type="hidden" name="format" value="html">{{with .Repo}}<input name="repo" value="{{.}}" type="hidden">{{end}}
<button type="submit" class="afbtn"{{if not .Repo}} disabled title="Choose a repository first: Auto Fix works on one repository at a time"{{else}} title="{{product}} Agent decides every open finding in {{.Repo}}; you apply the plan with one click" data-busy="{{product}} Agent is reviewing…"{{end}}><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3l1.8 4.7L18.5 9.5l-4.7 1.8L12 16l-1.8-4.7L5.5 9.5l4.7-1.8zM18 15l.9 2.1L21 18l-2.1.9L18 21l-.9-2.1L15 18l2.1-.9z"/></svg>Auto Fix</button></form>{{end}}
{{define "autofix"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Auto Fix · {{.Product}}</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "findings"}}
<p><a href="/findings?repo={{.Plan.Repo}}">← Findings in {{.Plan.Repo}}</a></p>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{with .Plan}}
<div class="pagehead"><div><h1>Auto Fix plan</h1><div class="sub">{{product}} Agent decided every open finding in <strong>{{.Repo}}</strong>{{with .Agent}}, using {{.}}{{end}}. Nothing has changed yet: untick anything you disagree with, then apply.</div></div></div>
<div class="afsum"><div class="afk accept"><b>{{.Sum.Accept}}</b><span>to accept</span></div><div class="afk reject"><b>{{.Sum.Reject}}</b><span>to reject</span></div><div class="afk leave"><b>{{.Sum.Leave}}</b><span>left for you</span></div></div>
{{with .AgentNote}}<div class="banner">{{.}}</div>{{end}}
{{if .Applied}}<div class="banner good">This plan was applied. <a href="/findings?repo={{.Repo}}">Back to the findings</a>.</div>{{end}}
{{if .Rows}}<form method="post" action="/api/findings/autofix/{{.ID}}/apply"><input type="hidden" name="format" value="html">
<div class="card table"><table class="mt afplan"><tr><th style="width:36px"></th><th>Decision</th><th>Finding</th><th>Why</th><th class="num">Confidence</th></tr>
{{range .Rows}}<tr class="af-{{.Action}}"><td>{{if ne .Action "leave"}}<input type="checkbox" name="pick" value="{{.FindingID}}" checked aria-label="Apply this decision">{{end}}</td>
<td><span class="afact {{.Action}}">{{if eq .Action "accept"}}Accept{{else if eq .Action "reject"}}Reject{{else}}Leave for you{{end}}</span>{{with .RejectAs}}<div class="muted">{{reasonlabel .}}</div>{{end}}</td>
<td><a href="/findings/{{.FindingID}}">{{.Item.Name}}</a><div class="muted"><span class="code">{{.Item.Location.File}}{{if .Item.Location.StartLine}}:{{.Item.Location.StartLine}}{{end}}</span>{{with .Item.Location.Symbol}} in {{.}}{{end}} · <span class="sev {{lower .Item.Severity}}">{{.Item.Severity}}</span></div></td>
<td>{{.Reason}}<div class="muted">{{if eq .By "agent"}}by {{product}} Agent{{else}}from the confidence score{{end}}{{with .Overruled}} · guardrail: {{.}}{{end}}</div></td>
<td class="num">{{template "confpill" .Confidence}}</td></tr>{{end}}</table></div>
{{if not .Applied}}<div class="afapply"><button type="submit" data-busy="Applying…"{{if and (eq .Sum.Accept 0) (eq .Sum.Reject 0)}} disabled{{end}}>Apply plan</button>
<span class="muted">{{if $.GitHubOn}}{{if $.SignedIn}}Accepted fixes go into one pull request for {{.Repo}}, opened as you; it merges once the repository's checks pass.{{else}}Accepted fixes are recorded; sign in with GitHub to have them opened as one pull request.{{end}}{{else}}Accepted fixes are recorded with their changes to apply; connect GitHub to get one pull request instead.{{end}} Rejected findings are hidden and listed under Rejected.</span></div>{{end}}
</form>{{else}}<div class="card empty">Nothing is open in {{.Repo}}.</div>{{end}}
<p class="muted" style="margin-top:14px">Guardrails: {{product}} Agent accepts only a checked code change that adds protective code and does not rewrite existing lines, at {{pct $.Policy.AgentAcceptFloor}} confidence or more; it rejects only with one of the fixed reasons, at {{pct $.Policy.AgentRejectCeil}} or less. Without the agent, the score accepts at {{pct $.Policy.AcceptAt}} and rejects at {{pct $.Policy.RejectAt}} only with a concrete reason. Decisions are recorded as the agent's.</p>
{{end}}
</main></body></html>{{end}}`
