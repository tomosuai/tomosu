// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Auto Fix on the Findings page. For the chosen repository, Tomosu Agent
// decides every open finding — accept, reject with a reason, or leave for
// a person — and shows the plan with a confidence score and a reason for
// each. One click applies it: that click is the person's explicit Accept.
// Accepted fixes then go into one pull request for the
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
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/fixsafety"
	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/outcome"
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
	ID string
	// Repo is the repository the plan covers; for a service's plan it is
	// "" and Service names the service instead.
	Repo    string
	Service string
	// Repos are the repositories the plan's findings belong to; Apply
	// opens one pull request for each.
	Repos []string
	// Back is where the plan's page links back to, and where Apply returns.
	Back string
	// NoIndex counts the service's signals left out because no code index
	// ties them to a repository.
	NoIndex int
	Actor   string
	At      time.Time
	Rows    []planRow
	Sum     autofix.Summary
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

// claim marks a plan as applied, once: false when it was already.
func (p *planStore) claim(pl *autofixPlan) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pl.Applied {
		return false
	}
	pl.Applied = true
	return true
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
	mux.HandleFunc("GET /api/autofix/{id}", s.autofixGet)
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
	if s.cfg.Fixes != nil {
		for _, t := range s.cfg.Fixes.All() {
			h := out[t.CheckID]
			switch t.Stage {
			case outcome.StageKept:
				h.Kept++
			case outcome.StageReverted:
				h.Reverted++
			}
			if s.cfg.FixSafety != nil && s.cfg.FixSafety.Entitled() {
				if v, ok := s.cfg.FixSafety.Verdict(t.FindingID); ok {
					switch v.Verdict {
					case fixsafety.VerdictImproved, fixsafety.VerdictNoChange:
						h.HeldUp++
					case fixsafety.VerdictRegressed:
						h.Regressed++
					}
				}
			}
			out[t.CheckID] = h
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

// planRequest is what a plan is made from, worked out from the request
// before any slow work starts.
type planRequest struct {
	Items   []book.Item
	Repo    string
	Service string
	Repos   []string
	Back    string
	NoIndex int
	Actor   string
}

// autofixStart makes a plan for one repository, or for one service's
// What to fix (runtime findings), and shows it. With background=1 (the
// console's JavaScript) it answers at once with a task to follow in the
// progress window, and the plan is made on the engine meanwhile.
func (s *server) autofixStart(w http.ResponseWriter, r *http.Request) {
	q, code, msg := s.planRequest(r)
	if code != 0 {
		redirectOr(w, r, q.Back, code, msg, nil)
		return
	}
	if inBackground(r) {
		scope := firstOr(q.Service, q.Repo)
		if q.Service != "" {
			scope = "service " + q.Service
		}
		t, started := s.tasks.start("autofix", scope, "Auto Fix · "+scope, q.Actor)
		if started {
			go s.planTask(t.ID, q)
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"task": t})
		return
	}
	pl := s.buildPlan(r.Context(), q, nil)
	if !wantsHTML(r) {
		writeJSON(w, http.StatusOK, map[string]any{"plan": pl.ID, "repo": pl.Repo, "service": pl.Service, "repos": pl.Repos, "summary": pl.Sum, "decisions": decisionsOf(pl), "agent": pl.Agent, "agent_note": pl.AgentNote, "no_index": pl.NoIndex})
		return
	}
	http.Redirect(w, r, "/findings/autofix/"+pl.ID, http.StatusSeeOther)
}

// planTask makes a plan as a background task.
func (s *server) planTask(id string, q planRequest) {
	defer func() {
		if p := recover(); p != nil {
			s.tasks.update(id, func(t *task) { t.Done, t.Error = true, fmt.Sprint("Auto Fix stopped: ", p) })
		}
	}()
	pl := s.buildPlan(context.Background(), q, func(step string, pct int) { s.tasks.progress(id, step, pct) })
	s.tasks.update(id, func(t *task) {
		t.Done, t.Pct, t.Step = true, 100, ""
		t.Note = fmt.Sprintf("%d to accept, %d to reject, %d left for you", pl.Sum.Accept, pl.Sum.Reject, pl.Sum.Leave)
		if pl.AgentNote != "" && pl.Agent != "" {
			t.Note += " · " + pl.AgentNote
		}
		t.Link, t.LinkText = "/findings/autofix/"+pl.ID, "View plan"
	})
}

// planRequest checks the request (the right to make changes included)
// and gathers the open findings the plan covers. A non-zero code is a
// refusal, with q.Back as where to send the person.
func (s *server) planRequest(r *http.Request) (q planRequest, code int, msg string) {
	repo := strings.TrimSpace(r.FormValue("repo"))
	svcID := strings.TrimSpace(r.FormValue("service"))
	q.Back = "/findings"
	if repo != "" {
		q.Back = "/findings?repo=" + url.QueryEscape(repo)
	}
	switch {
	case svcID != "":
		id, err := strconv.ParseInt(svcID, 10, 64)
		if err != nil || s.cfg.Runtime == nil {
			q.Back = "/runtime"
			return q, http.StatusBadRequest, "no such service"
		}
		q.Back = "/services/" + svcID + "#fix"
		d, err := s.cfg.Runtime.Service(id)
		if err != nil || d == nil {
			q.Back = "/runtime"
			return q, http.StatusNotFound, "no such service"
		}
		q.Service = firstOr(d.Summary.ServiceKeyString(), "this service")
		for _, it := range s.serviceItems(r, d.Summary.ServiceKeyString()) {
			switch {
			case it.Reaction != nil:
			case it.Location.Repo == "":
				q.NoIndex++
			default:
				q.Items = append(q.Items, it)
			}
		}
	case repo != "":
		q.Repo = repo
		all, _ := s.cfg.Recs.List(r.Context(), book.Filter{View: "open"})
		for _, it := range all {
			if it.Location.Repo == repo && it.Reaction == nil {
				q.Items = append(q.Items, it)
			}
		}
	default:
		return q, http.StatusBadRequest, "choose a repository first: Auto Fix works on one repository at a time"
	}
	// The right to make changes in every repository the plan touches.
	q.Repos = reposOf(q.Items)
	actor, msg, ok := "", "", true
	if len(q.Repos) == 0 {
		actor, msg, ok = s.allow(r, scopeWrite, repo)
	}
	for _, rp := range q.Repos {
		if actor, msg, ok = s.allow(r, scopeWrite, rp); !ok {
			break
		}
	}
	if !ok {
		return q, http.StatusUnauthorized, msg
	}
	q.Actor = actor
	return q, 0, ""
}

// buildPlan makes the plan, keeps it and records it in the audit log. The
// plan is made even if the browser stops waiting (a reload, a closed tab):
// the agent's review is bounded by triageBudget, not by the request, so a
// long review is never cut short half way. progress may be nil.
func (s *server) buildPlan(ctx context.Context, q planRequest, progress func(step string, pct int)) *autofixPlan {
	if progress == nil {
		progress = func(string, int) {}
	}
	pl := s.makePlan(context.WithoutCancel(ctx), q.Items, q.Actor, progress)
	pl.Repo, pl.Service, pl.Repos, pl.Back, pl.NoIndex = q.Repo, q.Service, q.Repos, q.Back, q.NoIndex
	if q.Service != "" {
		pl.Repo = ""
	}
	s.plans.put(pl)
	s.event("auto fix", q.Actor, fmt.Sprintf("%s planned %d to accept, %d to reject, %d to leave in %s", finding.Agent(), pl.Sum.Accept, pl.Sum.Reject, pl.Sum.Leave, pl.Scope()))
	return pl
}

// Scope names what the plan covers, for its page and the audit log.
func (pl *autofixPlan) Scope() string {
	if pl.Service != "" {
		return "service " + pl.Service
	}
	return pl.Repo
}

// reposOf lists the repositories of the items, in first-seen order.
func reposOf(items []book.Item) []string {
	seen := map[string]bool{}
	var out []string
	for _, it := range items {
		if rp := it.Location.Repo; rp != "" && !seen[rp] {
			seen[rp] = true
			out = append(out, rp)
		}
	}
	return out
}

func decisionsOf(pl *autofixPlan) []autofix.Decision {
	out := make([]autofix.Decision, len(pl.Rows))
	for i, row := range pl.Rows {
		out[i] = row.Decision
	}
	return out
}

// makePlan scores the open findings given, asks the agent when model
// assist is on, and applies the guardrails.
func (s *server) makePlan(ctx context.Context, open []book.Item, actor string, progress func(step string, pct int)) *autofixPlan {
	pl := &autofixPlan{ID: newPlanID(), Actor: actor, At: time.Now()}
	progress(fmt.Sprintf("Scoring %d open finding%s", len(open), plural(len(open))), 5)
	hist := s.histories(ctx)
	p := autofix.DefaultPolicy
	for _, it := range open {
		c := autofix.Score(it.Finding, hist[it.CheckID])
		pl.Rows = append(pl.Rows, planRow{Decision: autofix.ByScore(it.Finding, c, hist[it.CheckID], p), Item: it})
	}
	if mc, on := s.agentModel(); on && len(pl.Rows) > 0 {
		s.agentReview(ctx, pl, mc, hist, p, progress)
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
func (s *server) agentReview(ctx context.Context, pl *autofixPlan, mc models.Config, hist map[string]autofix.History, p autofix.Policy, progress func(step string, pct int)) {
	ctx, cancel := context.WithTimeout(ctx, triageBudget)
	defer cancel()
	pl.Agent = mc.Name()
	n := min(len(pl.Rows), triageMax)
	var failed error
	for start := 0; start < n; start += triageBatch {
		end := min(start+triageBatch, n)
		progress(fmt.Sprintf("%s is reviewing findings %d–%d of %d", finding.Agent(), start+1, end, n), 10+85*start/n)
		in := models.TriageInput{Repo: firstOr(pl.Repo, strings.Join(pl.Repos, ", ")), Reasons: graph.RejectReasons}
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
	if v := s.priView(); v != nil && v.signed {
		data["PRIOn"] = true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "autofix", data)
}

// applyRequest is what applying a plan needs, read from the request
// before any slow work starts (a background task outlives the request).
type applyRequest struct {
	Plan   *autofixPlan
	Keep   map[string]bool
	Source string
	Actor  string
	// PRs is true when accepted fixes can go into pull requests opened as
	// Login with Token; otherwise PRNote may say why they cannot.
	PRs    bool
	Token  string
	Login  string
	PRNote string
	// Base is the console's address, for links in pull requests.
	Base string
	// Forge, when set, opens the requests on GitLab or Bitbucket as the
	// person signed in there; ForgeRepos are the repositories they reach.
	Forge      fixpr.Forge
	ForgeRepos map[string]bool
	// Note, Event and Done replace the Auto Fix wording when another
	// action (Accept all) applies a plan: the note on each decision, the
	// audit entry's verb and the banner the Findings page shows.
	Note, Event, Done string
}

// applyResult is what applying a plan did.
type applyResult struct {
	Accepted, Rejected, Skipped int
	Problems                    []string
	PR, PRNote                  string
	// Gate is the CI/CD check's answer when it held the pull request back,
	// and GateID where the page finds it.
	Gate   *fixpr.GateBlocked
	GateID string
	// Dest is the page that shows the result.
	Dest string
}

// autofixApply applies the decisions the person kept ticked. With
// background=1 it answers at once with a task for the progress window.
func (s *server) autofixApply(w http.ResponseWriter, r *http.Request) {
	pl := s.plans.get(r.PathValue("id"))
	if pl == nil {
		redirectOr(w, r, "/findings", http.StatusNotFound, "that Auto Fix plan has expired; run Auto Fix again", nil)
		return
	}
	self := "/findings/autofix/" + pl.ID
	actor, msg, ok := s.allow(r, scopeWrite, pl.Repo)
	for _, rp := range pl.Repos {
		if !ok {
			break
		}
		actor, msg, ok = s.allow(r, scopeWrite, rp)
	}
	if !ok {
		redirectOr(w, r, self, http.StatusUnauthorized, msg, nil)
		return
	}
	if !s.plans.claim(pl) {
		redirectOr(w, r, self, http.StatusConflict, "this plan was applied already", nil)
		return
	}
	_ = r.ParseForm()
	ar := applyRequest{Plan: pl, Keep: map[string]bool{}, Actor: actor, Base: baseURL(r), Source: "agent"}
	for _, id := range r.Form["pick"] {
		ar.Keep[id] = true
	}
	if wantsHTML(r) || inBackground(r) {
		ar.Source = "ui:agent"
	}
	if actor != "machine key" {
		ar.Source += ":" + actor
	}
	s.prSession(r, &ar)
	if inBackground(r) {
		t, _ := s.tasks.start("apply", pl.ID, "Apply plan · "+pl.Scope(), actor)
		go s.applyTask(t.ID, ar)
		writeJSON(w, http.StatusAccepted, map[string]any{"task": t})
		return
	}
	res := s.applyPlan(context.WithoutCancel(r.Context()), ar, nil)
	if !wantsHTML(r) {
		writeJSON(w, http.StatusOK, map[string]any{"accepted": res.Accepted, "rejected": res.Rejected, "skipped": res.Skipped, "pull_request": res.PR, "note": res.PRNote, "problems": res.Problems, "gate": res.Gate})
		return
	}
	http.Redirect(w, r, res.Dest, http.StatusSeeOther)
}

// prSession reads the person's code-host sign-in into ar, so the pull
// requests for accepted fixes are opened as them; without one, PRNote
// says why they cannot be opened.
func (s *server) prSession(r *http.Request, ar *applyRequest) {
	if fse := s.forgeSession(r); fse != nil && s.cfg.FixPRs != nil {
		if tok, err := s.forgeToken(r.Context(), r, fse); err != nil {
			ar.PRNote = "Sign in with " + forge.Title(fse.host) + " again to open the " + forge.RequestWord(fse.host) + ": " + err.Error()
		} else {
			ar.PRs, ar.Login = true, fse.user.Login
			ar.Forge = forge.Bound{C: forge.New(s.forgeApp(fse.host)), Tok: tok}
			ar.ForgeRepos = map[string]bool{}
			for k := range fse.repoMap() {
				ar.ForgeRepos[k] = true
			}
		}
	} else if s.cfg.FixPRs != nil && s.app() != nil {
		if s.githubSession(r) == nil {
			ar.PRNote = "Sign in with GitHub to open the pull request for them."
		} else if tok, user, err := s.GitHubToken(r.Context(), r); err != nil {
			ar.PRNote = "Sign in with GitHub again to open the pull request: " + err.Error()
		} else {
			ar.PRs, ar.Token, ar.Login = true, tok, user.Login
		}
	}
}

// applyTask applies a plan as a background task.
func (s *server) applyTask(id string, ar applyRequest) {
	defer func() {
		if p := recover(); p != nil {
			s.tasks.update(id, func(t *task) { t.Done, t.Error = true, fmt.Sprint("Applying the plan stopped: ", p) })
		}
	}()
	res := s.applyPlan(context.Background(), ar, func(step string, pct int) { s.tasks.progress(id, step, pct) })
	s.tasks.update(id, func(t *task) {
		t.Done, t.Pct, t.Step = true, 100, ""
		t.Note = fmt.Sprintf("%d accepted, %d rejected", res.Accepted, res.Rejected)
		if ar.Done != "" {
			t.Note = fmt.Sprintf("%d accepted", res.Accepted)
		}
		if res.Skipped > 0 {
			t.Note += fmt.Sprintf(", %d decided meanwhile and left as they were", res.Skipped)
		}
		if res.PRNote != "" {
			t.Note += ". " + res.PRNote
		}
		if len(res.Problems) > 0 {
			t.Note += ". Some decisions were not recorded: " + strings.Join(res.Problems, "; ")
		}
		t.PR = res.PR
		t.Link, t.LinkText = res.Dest, "View"
	})
}

// applyPlan records the kept decisions and opens one pull request per
// repository for everything accepted. progress may be nil.
func (s *server) applyPlan(ctx context.Context, ar applyRequest, progress func(step string, pct int)) applyResult {
	if progress == nil {
		progress = func(string, int) {}
	}
	pl := ar.Plan
	var res applyResult
	var todo []planRow
	for _, row := range pl.Rows {
		if ar.Keep[row.FindingID] && row.Action != autofix.Leave {
			todo = append(todo, row)
		}
	}
	for i, row := range todo {
		progress(fmt.Sprintf("Recording decision %d of %d", i+1, len(todo)), 5+65*i/len(todo))
		cur, err := s.cfg.Recs.Get(ctx, row.FindingID)
		if err != nil || cur == nil || cur.Reaction != nil {
			res.Skipped++ // decided meanwhile, or gone
			continue
		}
		note := "Auto Fix plan " + pl.ID + " (" + row.By + "): " + row.Reason
		if ar.Note != "" {
			note = ar.Note
		}
		if len(note) > 500 {
			note = note[:500]
		}
		reaction, reason := graph.ReactionAccepted, ""
		if row.Action == autofix.Reject {
			reaction, reason = graph.ReactionRejected, row.RejectAs
		}
		if _, err := s.cfg.Recs.React(ctx, row.FindingID, reaction, reason, note, ar.Source); err != nil {
			res.Problems = append(res.Problems, row.FindingID+": "+err.Error())
			continue
		}
		if reaction == graph.ReactionAccepted {
			res.Accepted++
		} else {
			res.Rejected++
		}
	}
	if ar.Event != "" {
		s.event(ar.Event, ar.Actor, fmt.Sprintf("accepted: %d finding(s) in %s, %d already decided", res.Accepted, pl.Scope(), res.Skipped))
	} else {
		s.event("auto fix", ar.Actor, fmt.Sprintf("applied the plan for %s: %d accepted, %d rejected", pl.Scope(), res.Accepted, res.Rejected))
	}
	// One pull request per repository for everything accepted, opened as
	// the person.
	if res.Accepted > 0 && s.cfg.FixPRs != nil && ar.Forge != nil {
		progress("Opening the "+forge.RequestWord(ar.Forge.Name()), 80)
		var gb *fixpr.GateBlocked
		res.PR, res.PRNote, gb = s.applyOnForge(ctx, ar, todo)
		if gb != nil {
			res.Gate, res.GateID = gb, s.gates.put(gb)
			s.event("ci/cd check", ar.Login, "held back the "+forge.RequestWord(ar.Forge.Name())+": "+gb.Error())
		}
	} else if res.Accepted > 0 && s.cfg.FixPRs != nil && s.app() != nil {
		if !ar.PRs {
			res.PRNote = ar.PRNote
		} else {
			pending := s.pendingPRsIn(ctx)
			var opened, failed []string
			for i, rp := range pl.Repos {
				items := pending[rp]
				if len(items) == 0 {
					continue
				}
				progress("Opening the pull request for "+rp, 75+20*i/len(pl.Repos))
				pr, perr := s.cfg.FixPRs.OpenBatch(ctx, items, ar.Token, ar.Login, func(id string) string { return ar.Base + "/findings/" + url.PathEscape(id) })
				if perr != nil {
					if gb := gateOf(perr); gb != nil {
						s.event("ci/cd check", ar.Login, "held back the pull request for "+rp+": "+gb.Error())
						if res.Gate == nil {
							res.Gate, res.GateID = gb, s.gates.put(gb)
							res.PRNote = gateText(gb)
						} else {
							failed = append(failed, rp+": "+gb.Error())
						}
						continue
					}
					failed = append(failed, rp+": "+perr.Error())
					continue
				}
				opened = append(opened, pr.PR.URL)
				s.event("fix pull request", ar.Login, "opened one pull request for "+strconv.Itoa(len(pr.Records))+" accepted fixes in "+rp+" (Auto Fix)")
			}
			if len(opened) > 0 {
				res.PR = opened[0]
			}
			if len(opened) > 1 {
				res.PRNote = fmt.Sprintf("Opened %d pull requests, one per repository: %s.", len(opened), strings.Join(opened, " "))
			}
			if len(failed) > 0 {
				res.PRNote = strings.TrimSpace(res.PRNote + " Did not open: " + strings.Join(failed, "; "))
			}
		}
	}
	done := "autofix"
	if ar.Done != "" {
		done = ar.Done
	}
	q := url.Values{"done": {done}, "na": {strconv.Itoa(res.Accepted)}, "nr": {strconv.Itoa(res.Rejected)}}
	if ar.Done != "" {
		q.Set("n", strconv.Itoa(res.Accepted))
	}
	if pl.Repo != "" {
		q.Set("repo", pl.Repo)
	}
	if res.Skipped > 0 {
		q.Set("skipped", strconv.Itoa(res.Skipped))
	}
	if len(res.Problems) > 0 {
		q.Set("problem", "Some decisions were not recorded: "+strings.Join(res.Problems, "; "))
	}
	if res.PR != "" {
		q.Set("pr", res.PR)
	}
	if res.GateID != "" {
		// The page shows the blocked notice with its list; the note would
		// only repeat it.
		q.Set("gate", res.GateID)
	} else if res.PRNote != "" {
		q.Set("prnote", res.PRNote)
	}
	res.Dest = "/findings?" + q.Encode()
	if pl.Service != "" {
		path, frag, _ := strings.Cut(pl.Back, "#")
		res.Dest = path + "?" + q.Encode()
		if frag != "" {
			res.Dest += "#" + frag
		}
	}
	return res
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

const autofixHTML = `{{define "confpill"}}{{with .}}<span class="confpill {{.Band}}" title="{{.Explain}}">{{.Percent}}%</span>{{with .FixLabel}}<span class="fixready fr-{{$.Fix}}" title="{{$.FixNote}}">{{.}}</span>{{end}}{{end}}{{end}}
{{define "autofixbtn"}}<form method="post" action="/findings/autofix" class="inline autofix" data-task-form><input type="hidden" name="format" value="html">{{with .Repo}}<input name="repo" value="{{.}}" type="hidden">{{end}}
<button type="submit" class="afbtn"{{if not .Repo}} disabled title="Choose a repository first: Auto Fix works on one repository at a time"{{else}} title="{{product}} Agent decides every open finding in {{.Repo}}; you apply the plan with one click" data-busy="{{product}} Agent is reviewing…"{{end}}><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3l1.8 4.7L18.5 9.5l-4.7 1.8L12 16l-1.8-4.7L5.5 9.5l4.7-1.8zM18 15l.9 2.1L21 18l-2.1.9L18 21l-.9-2.1L15 18l2.1-.9z"/></svg>Auto Fix</button></form>{{end}}
{{define "autofixsvc"}}<form method="post" action="/findings/autofix" class="inline autofix" data-task-form><input type="hidden" name="format" value="html"><input name="service" value="{{.ID}}" type="hidden">
<button type="submit" class="afbtn"{{if not .On}} disabled title="Nothing open with a code index to decide"{{else}} title="{{product}} Agent decides every open finding on this service; you apply the plan with one click" data-busy="{{product}} Agent is reviewing…"{{end}}><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3l1.8 4.7L18.5 9.5l-4.7 1.8L12 16l-1.8-4.7L5.5 9.5l4.7-1.8zM18 15l.9 2.1L21 18l-2.1.9L18 21l-.9-2.1L15 18l2.1-.9z"/></svg>Auto Fix</button></form>{{end}}
{{define "autofixdone"}}{{if eq .Done "autofix"}}<div class="banner good"><strong>Auto Fix applied{{with .Repo}} in {{.}}{{end}}: {{.NA}} accepted, {{.NR}} rejected.</strong> {{with .PR}}<a href="{{.}}">Pull request opened →</a>{{end}} {{with .PRNote}}{{.}}{{end}}{{if .SkippedN}} {{.SkippedN}} were already decided.{{end}}</div>{{end}}{{end}}
{{define "autofix"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Auto Fix · {{.Product}}</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "findings"}}
<p><a href="{{.Plan.Back}}">← {{if .Plan.Service}}What to fix on {{.Plan.Service}}{{else}}Findings in {{.Plan.Repo}}{{end}}</a></p>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{with .Plan}}
<div class="pagehead"><div><h1>Auto Fix plan</h1><div class="sub">{{product}} Agent decided every open finding {{if .Service}}on the service <strong>{{.Service}}</strong>{{else}}in <strong>{{.Repo}}</strong>{{end}}. Untick anything you disagree with, then apply.</div></div></div>
<div class="afsum"><div class="afk accept"><b>{{.Sum.Accept}}</b><span>to accept</span></div><div class="afk reject"><b>{{.Sum.Reject}}</b><span>to reject</span></div><div class="afk leave"><b>{{.Sum.Leave}}</b><span>for you to read</span></div></div>
{{with .AgentNote}}<div class="banner">{{.}}</div>{{end}}
{{if and $.PRIOn .Sum.Accept (not .Applied)}}<div class="banner good">Applying this plan counts <strong>{{.Sum.Accept}}</strong> more fix{{if ne .Sum.Accept 1}}es{{end}} in the PRI at once; the score updates within seconds.</div>{{end}}
{{with .NoIndex}}<div class="banner">{{.}} signal{{if ne . 1}}s{{end}} on this service {{if eq . 1}}has{{else}}have{{end}} no code index tying {{if eq . 1}}it{{else}}them{{end}} to a repository and {{if eq . 1}}is{{else}}are{{end}} left out. See Setup health.</div>{{end}}
{{if .Applied}}<div class="banner good">This plan was applied. <a href="{{.Back}}">Back</a>.</div>{{end}}
{{if .Rows}}<form method="post" action="/api/findings/autofix/{{.ID}}/apply" data-task-form><input type="hidden" name="format" value="html">
<div class="card table"><table class="mt afplan"><tr><th style="width:36px"></th><th>Decision</th><th>Finding</th><th>Why</th><th class="num">Confidence</th></tr>
{{range .Rows}}<tr class="af-{{.Action}}"><td>{{if ne .Action "leave"}}<input type="checkbox" name="pick" value="{{.FindingID}}" checked aria-label="Apply this decision">{{end}}</td>
<td><span class="afact {{.Action}}">{{if eq .Action "accept"}}Accept{{else if eq .Action "reject"}}Reject{{else}}For you to read{{end}}</span>{{with .RejectAs}}<div class="muted">{{reasonlabel .}}</div>{{end}}</td>
<td><a href="/findings/{{.FindingID}}">{{.Item.Name}}</a><div class="muted"><span class="code">{{.Item.Location.File}}{{if .Item.Location.StartLine}}:{{.Item.Location.StartLine}}{{end}}</span>{{with .Item.Location.Symbol}} in {{.}}{{end}} · <span class="sev {{lower .Item.Severity}}">{{.Item.Severity}}</span></div></td>
<td>{{.Reason}}<div class="muted">{{if eq .By "agent"}}by {{product}} Agent{{else}}from the confidence score{{end}}{{with .Overruled}} · guardrail: {{.}}{{end}}</div></td>
<td class="num">{{template "confpill" .Confidence}}</td></tr>{{end}}</table></div>
{{if not .Applied}}<div class="afapply"><button type="submit" data-busy="Applying…"{{if and (eq .Sum.Accept 0) (eq .Sum.Reject 0)}} disabled{{end}}>Apply plan</button>
<span class="muted">{{if $.GitHubOn}}{{if $.SignedIn}}Accepted fixes go into one pull request{{if .Service}} per repository{{end}}.{{else}}Sign in with GitHub to open them as one pull request.{{end}}{{else}}Connect GitHub to open them as one pull request.{{end}}</span></div>{{end}}
</form>{{else}}<div class="card empty">Nothing is open {{if .Service}}on {{.Service}}{{else}}in {{.Repo}}{{end}}.</div>{{end}}
<p class="muted" style="margin-top:14px">Every finding with a code change at {{pct $.Policy.AcceptAt}} confidence or more is ticked to accept. Nothing is applied until you press Apply plan, and each pull request still has to pass your repository's checks.</p>
{{end}}
</main></body></html>{{end}}`

// applyOnForge opens the fix requests for an applied plan on GitLab or
// Bitbucket: the first accepted fix of a repository opens its request and
// the others are added to it.
func (s *server) applyOnForge(ctx context.Context, ar applyRequest, rows []planRow) (string, string, *fixpr.GateBlocked) {
	host := ar.Forge.Name()
	var urls, failed []string
	seen := map[string]bool{}
	var items []*book.Item
	for _, row := range rows {
		if row.Action != autofix.Accept {
			continue
		}
		it, err := s.cfg.Recs.Get(ctx, row.FindingID)
		if err != nil || it == nil || !it.Fix.HasChange() {
			continue
		}
		if (it.Location.Host != "" && it.Location.Host != host) || (it.Location.Host == "" && !ar.ForgeRepos[strings.ToLower(it.Location.Repo)]) {
			continue
		}
		items = append(items, it)
	}
	// The CI/CD check looks at every change at once, so the model is asked
	// once and not once per request.
	if gc, ok := s.cfg.FixPRs.(GateChecker); ok && len(items) > 0 {
		if err := gc.CheckGate(ctx, items); err != nil {
			if gb := gateOf(err); gb != nil {
				return "", gateText(gb), gb
			}
			return "", "Not opened: " + err.Error(), nil
		}
		ctx = fixpr.WithGateChecked(ctx)
	}
	for _, it := range items {
		rec, err := s.cfg.FixPRs.OpenOn(ctx, it, ar.Forge, ar.Login, ar.Base+"/findings/"+url.PathEscape(it.ID))
		if err != nil {
			failed = append(failed, it.ID+": "+err.Error())
			continue
		}
		if !seen[rec.URL] {
			seen[rec.URL] = true
			urls = append(urls, rec.URL)
		}
	}
	note := ""
	if len(urls) > 1 {
		note = fmt.Sprintf("Opened %d %ss, one per repository and branch: %s.", len(urls), forge.RequestWord(host), strings.Join(urls, " "))
	}
	if len(failed) > 0 {
		note = strings.TrimSpace(note + " Not added: " + strings.Join(failed, "; "))
	}
	first := ""
	if len(urls) > 0 {
		first = urls[0]
	}
	return first, note, nil
}

// autofixGet is a plan as JSON, for `autofix show` and `autofix apply`.
func (s *server) autofixGet(w http.ResponseWriter, r *http.Request) {
	pl := s.plans.get(r.PathValue("id"))
	if pl == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "that Auto Fix plan has expired; run Auto Fix again"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": pl.ID, "repo": pl.Repo, "service": pl.Service, "repos": pl.Repos, "summary": pl.Sum, "decisions": decisionsOf(pl), "agent": pl.Agent, "agent_note": pl.AgentNote, "no_index": pl.NoIndex})
}
