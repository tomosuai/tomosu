// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
)

// agentParallel is how many runtime investigations and draft requests run
// at once. Model work is time-boxed and budgeted per run; this keeps a burst
// of production signals from starting dozens of runs together.
const agentParallel = 2

// agentRuntimeEligible is a runtime finding no rule explains, which Tomosu
// Agent may investigate.
func agentRuntimeEligible(f finding.Finding) bool {
	return f.Origin == finding.OriginRuntime && !f.AISuggested() && !f.Fix.HasChange()
}

// agentPriority orders production problems for Tomosu Agent: errors with a
// code (HTTP, gRPC, database, cache, model provider) and database, queue,
// cache and log-failure signals first, then by weight.
func agentPriority(f finding.Finding) int {
	switch {
	case strings.HasPrefix(f.Category, "E"):
		return 0
	case f.Category == "R08" || f.Category == "R09" || f.Category == "R10" || f.Category == "R16" || f.Category == "R11":
		return 1
	}
	return 2
}

type agentJob struct {
	key  string
	f    finding.Finding
	prio int
}

func sortJobs(js []agentJob) {
	sort.SliceStable(js, func(a, b int) bool {
		if js[a].prio != js[b].prio {
			return js[a].prio < js[b].prio
		}
		return js[a].f.Weight > js[b].f.Weight
	})
}

// withAgentNote returns f with Investigation.Agent set.
func withAgentNote(f finding.Finding, note string) finding.Finding {
	inv := &finding.Investigation{}
	if f.Investigation != nil {
		*inv = *f.Investigation
	}
	inv.Agent = note
	f.Investigation = inv
	return f
}

// agentBlocked says why Tomosu Agent cannot work on a finding in repo at
// commit, or "".
func (b *Book) agentBlocked(hook bool, repo, commit string) string {
	agent := finding.Agent()
	if !hook {
		return agent + " did not look: " + firstNonEmpty(b.cfg.AgentOff, "model assist for runtime findings is off")
	}
	if repo == "" {
		return agent + " did not look: the production data does not point at code in a repository with a code index"
	}
	if b.cfg.Sources[repo] == "" {
		return fmt.Sprintf("%s did not look: no source folder for %s. Set run.sources (or start with --source %s=<folder>) so the agent can read the code that is running",
			agent, repo, repo)
	}
	if b.cfg.Code == nil {
		return agent + " did not look: no code indexes are loaded"
	}
	if e, _ := b.cfg.Code.Deployed(repo, commit); e == nil {
		return fmt.Sprintf("%s did not look: there is no code index for %s. Build one in CI with `%s index` for every deploy",
			agent, repo, brand.BinaryName)
	}
	return ""
}

// agentCauses replaces each runtime finding no rule explains with what
// Tomosu Agent found for it, starts the agent on the most important ones not
// yet asked about, and says on every such finding what the agent did or why
// it did not look.
func (b *Book) agentCauses(fs []finding.Finding) []finding.Finding {
	var out []finding.Finding
	var pending []agentJob
	now := b.cfg.Now()
	g := b.gate()
	for _, f := range fs {
		if !agentRuntimeEligible(f) {
			out = append(out, f)
			continue
		}
		repo, commit := f.Location.Repo, f.Location.Commit
		if f.Investigation == nil || len(f.Investigation.Suspects) == 0 {
			out = append(out, withAgentNote(f, finding.Agent()+" did not look: the production data does not point at code in a repository with a code index"))
			continue
		}
		key := agentKey(f)
		b.mu.Lock()
		ans, asked := b.agentRT[key]
		running := b.inflight[key]
		may, why := b.mayStart(g, f, "looks for causes again")
		b.mu.Unlock()
		if asked && len(ans.Findings) > 0 {
			for _, a := range ans.Findings {
				a.Evidence = refreshEvidence(a.Evidence, f.Evidence)
				out = append(out, a)
			}
			continue
		}
		if why := b.agentBlocked(b.cfg.Investigate != nil, repo, commit); why != "" {
			out = append(out, withAgentNote(f, why))
			continue
		}
		switch {
		case running:
			out = append(out, withAgentNote(f, finding.Agent()+" is investigating this production problem"))
		case asked && now.Sub(ans.At) < agentRetry:
			out = append(out, withAgentNote(f, fmt.Sprintf("%s read the likely causes on %s and named no cause it could confirm in the code; it looks again when the evidence changes. Ask %s on this finding to look again now",
				finding.Agent(), ans.At.Local().Format("Jan 2 15:04"), finding.Agent())))
		case !may:
			out = append(out, withAgentNote(f, why))
		default:
			out = append(out, withAgentNote(f, "Queued for "+finding.Agent()))
			pending = append(pending, agentJob{key: key, f: f, prio: agentPriority(f)})
		}
	}
	sortJobs(pending)
	for i, j := range pending {
		if !b.claim(j.key) {
			b.mu.Lock()
			b.queued = b.queued || i < len(pending)
			b.mu.Unlock()
			break
		}
		b.mu.Lock()
		b.started(j.f.ID)
		b.mu.Unlock()
		e, _ := b.cfg.Code.Deployed(j.f.Location.Repo, j.f.Location.Commit)
		root := b.cfg.Sources[j.f.Location.Repo]
		go func(j agentJob) {
			got := b.cfg.Investigate(context.Background(), e, root, j.f)
			b.mu.Lock()
			defer b.mu.Unlock()
			delete(b.inflight, j.key)
			b.agentRT[j.key] = agentAnswer{At: b.cfg.Now(), Findings: got}
			b.saveAgentCache()
		}(j)
	}
	return mergeAgentCauses(out)
}

// claim marks key in flight if fewer than agentParallel jobs are running.
func (b *Book) claim(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.inflight) >= agentParallel || b.inflight[key] {
		return false
	}
	b.inflight[key] = true
	return true
}

// draftKey identifies a draft request for a rule finding production points
// at: the finding alone. The finding's id already changes with the code, so
// a new commit is drafted again. The signals routed to it are not part of
// the key: under steady load they come and go and change order from one
// evaluation to the next, and keying on them asked the model for the same
// function's fix again every few seconds.
func draftKey(f finding.Finding) string {
	return "draft|" + f.ID
}

// foldDraftKeys merges answers saved under the older keys
// ("draft|<id>|<signals>") into one per finding, keeping a drafted fix over
// an empty answer and the newer of two alike, so an upgraded engine reuses
// the drafts it already paid for instead of asking for them again.
func foldDraftKeys(m map[string]agentAnswer) {
	for k, ans := range m {
		rest, ok := strings.CutPrefix(k, "draft|")
		if !ok {
			continue
		}
		id, _, legacy := strings.Cut(rest, "|")
		if !legacy {
			continue
		}
		delete(m, k)
		nk := "draft|" + id
		if cur, ok := m[nk]; !ok || betterDraft(ans, cur) {
			m[nk] = ans
		}
	}
}

// betterDraft says whether answer a should replace b.
func betterDraft(a, b agentAnswer) bool {
	if ha, hb := hasDraft(a), hasDraft(b); ha != hb {
		return ha
	}
	return a.At.After(b.At)
}

func hasDraft(a agentAnswer) bool {
	return len(a.Findings) > 0 && a.Findings[0].Fix != nil && a.Findings[0].Fix.Kind == finding.FixAIDraft
}

// needsRuntimeDraft is a rule finding a runtime signal was routed to with no
// drop-in fix and no draft yet.
func needsRuntimeDraft(f finding.Finding) bool {
	return f.Origin == finding.OriginBoth && !f.AISuggested() && f.Location.Branch == "" && f.Location.File != "" &&
		!f.Fix.DropIn() && (f.Fix == nil || f.Fix.Kind != finding.FixAIDraft) && f.ThirdParty == ""
}

// draftCauses attaches Tomosu Agent's drafts to rule findings production
// points at that have no drop-in fix, and starts drafting the most
// important ones not yet asked about, one request per repository.
func (b *Book) draftCauses(fs []finding.Finding) []finding.Finding {
	byRepo := map[string][]int{}
	var order []string
	now := b.cfg.Now()
	g := b.gate()
	for i := range fs {
		f := fs[i]
		if !needsRuntimeDraft(f) {
			continue
		}
		key := draftKey(f)
		b.mu.Lock()
		ans, asked := b.agentRT[key]
		running := b.inflight["drafts|"+f.Location.Repo]
		may, why := b.mayStart(g, f, "drafts fixes again")
		b.mu.Unlock()
		if asked && hasDraft(ans) {
			d := ans.Findings[0]
			fs[i].Fix, fs[i].Model = d.Fix, d.Model
			continue
		}
		if why := b.agentBlocked(b.cfg.Draft != nil, f.Location.Repo, f.Location.Commit); why != "" {
			fs[i] = withAgentNote(f, strings.Replace(why, "did not look", "did not draft a fix", 1))
			continue
		}
		switch {
		case running:
			fs[i] = withAgentNote(f, finding.Agent()+" is drafting a fix for what production shows here")
		case asked && now.Sub(ans.At) < agentRetry:
			fs[i] = withAgentNote(f, fmt.Sprintf("%s tried to draft a fix on %s and none passed verification; the written guidance applies. Ask %s on this finding to try again now",
				finding.Agent(), ans.At.Local().Format("Jan 2 15:04"), finding.Agent()))
		case !may:
			fs[i] = withAgentNote(f, why)
		default:
			fs[i] = withAgentNote(f, "Queued for "+finding.Agent()+" to draft a fix")
			if _, ok := byRepo[f.Location.Repo]; !ok {
				order = append(order, f.Location.Repo)
			}
			byRepo[f.Location.Repo] = append(byRepo[f.Location.Repo], i)
		}
	}
	for _, repo := range order {
		idx := byRepo[repo]
		sort.SliceStable(idx, func(a, c int) bool {
			x, y := fs[idx[a]], fs[idx[c]]
			if px, py := agentPriority(x), agentPriority(y); px != py {
				return px < py
			}
			return x.Weight > y.Weight
		})
		if !b.claim("drafts|" + repo) {
			b.mu.Lock()
			b.queued = true
			b.mu.Unlock()
			break
		}
		work := make([]finding.Finding, 0, len(idx))
		b.mu.Lock()
		for _, i := range idx {
			work = append(work, fs[i])
			b.started(fs[i].ID)
		}
		b.mu.Unlock()
		e, _ := b.cfg.Code.Deployed(repo, work[0].Location.Commit)
		root := b.cfg.Sources[repo]
		go func(repo string, work []finding.Finding) {
			got := b.cfg.Draft(context.Background(), e, root, work)
			byID := map[string]finding.Finding{}
			for _, g := range got {
				byID[g.ID] = g
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			delete(b.inflight, "drafts|"+repo)
			at := b.cfg.Now()
			for _, w := range work {
				ans := agentAnswer{At: at}
				if g, ok := byID[w.ID]; ok && g.Fix != nil && g.Fix.Kind == finding.FixAIDraft {
					ans.Findings = []finding.Finding{g}
				}
				b.agentRT[draftKey(w)] = ans
			}
			b.saveAgentCache()
		}(repo, work)
	}
	return fs
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// dropFallbacks leaves out a fallback signal (one that catches any failure
// of its kind) when a more specific signal fires on the same subject of the
// same service: the specific one says more and has its own fixes.
func dropFallbacks(rt []finding.Finding, checks map[string]*rules.Check) []finding.Finding {
	subject := func(f finding.Finding) string {
		if len(f.Evidence) == 0 {
			return ""
		}
		return f.Evidence[0].Service + "\x00" + f.Evidence[0].Subject
	}
	isFallback := func(f finding.Finding) bool {
		c := checks[f.CheckID]
		return c != nil && c.Fallback
	}
	specific := map[string]bool{}
	for _, f := range rt {
		if s := subject(f); s != "" && !isFallback(f) {
			specific[s] = true
		}
	}
	out := rt[:0:0]
	for _, f := range rt {
		if isFallback(f) && specific[subject(f)] {
			continue
		}
		out = append(out, f)
	}
	return out
}
