// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/codehost"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/ui"
)

// Auto Contribute: one click on the Contributions page
// makes a plan for everything not yet sent: examples cleaned (contributions
// are open source), each rule tested against its examples, duplicates
// merged (by name, and by Tomosu Agent when it is on) and items with
// nothing to show left out with a reason. Apply plan sends what the person
// kept ticked as one pull request opened as them with their GitHub sign-in,
// or, without one, as GitHub "propose a file" links short enough for
// GitHub, one per part. Maintainers review and merge.

// autoItem is one prepared item of a batch.
type autoItem struct {
	draft  ui.ContributionDraft
	folder string
	status string // passes, needs work, example (no rule to test)
	notes  []string
	// key names the item in its plan; decision is send, merge (into the
	// item keyed into) or leave, with reason.
	key, decision, into, reason string
	// empty is true when no example survived: nothing to show maintainers.
	empty bool
	// merged are the sources of duplicates folded into this item.
	merged []string
}

func signOffFile(dataDir string) string {
	return filepath.Join(dataDir, "contributions", "signoff.txt")
}

func contributorFile(dataDir string) string {
	return filepath.Join(dataDir, "contributions", "contributor.json")
}

// SavedContributor is the credit and sign-off last used to contribute
// (Auto Contribute or one by one), "" before the first.
func (c *console) SavedContributor() (credit, signoff string) {
	var v struct{ Credit, SignOff string }
	if b, err := os.ReadFile(contributorFile(c.dataDir)); err == nil && json.Unmarshal(b, &v) == nil {
		credit, signoff = strings.TrimSpace(v.Credit), strings.TrimSpace(v.SignOff)
	} else if b, err := os.ReadFile(signOffFile(c.dataDir)); err == nil {
		signoff = strings.TrimSpace(string(b))
	}
	if !signOffRe.MatchString(signoff) {
		signoff = ""
	}
	if credit == "" && signoff != "" {
		credit = strings.TrimSpace(signoff[:strings.Index(signoff, "<")])
	}
	return credit, signoff
}

// SavedSignOff is the remembered sign-off, "" before the first contribution.
func (c *console) SavedSignOff() string {
	_, s := c.SavedContributor()
	return s
}

// RememberContributor keeps the credit and sign-off for the next form. A
// sign-off that is not "Name <email>" is not kept.
func (c *console) RememberContributor(credit, signoff string) {
	signoff = strings.TrimSpace(signoff)
	if !signOffRe.MatchString(signoff) {
		return
	}
	b, _ := json.Marshal(struct{ Credit, SignOff string }{strings.TrimSpace(credit), signoff})
	_ = os.MkdirAll(filepath.Dir(contributorFile(c.dataDir)), 0o755)
	_ = os.WriteFile(contributorFile(c.dataDir), b, 0o600)
}

// contribPlans are the Auto Contribute plans made but not yet applied,
// with their prepared items; they last planTTL.
var contribPlans = struct {
	sync.Mutex
	m map[string]*contribPlanState
}{m: map[string]*contribPlanState{}}

type contribPlanState struct {
	plan  ui.ContribPlan
	items []autoItem
}

const contribPlanTTL = time.Hour

// PlanBatch prepares the drafts (examples cleaned, rules tested) and
// decides each one: send, merge into a duplicate, or leave out with a
// reason. With Tomosu Agent on, the agent also finds duplicates the names
// alone do not show. Nothing is sent; ApplyBatch does that.
func (c *console) PlanBatch(ctx context.Context, drafts []ui.ContributionDraft, actor string, progress func(step string, pct int)) (*ui.ContribPlan, error) {
	if progress == nil {
		progress = func(string, int) {}
	}
	if len(drafts) == 0 {
		return nil, errors.New("nothing to contribute: everything has been sent already")
	}
	cfg := c.current()
	repo := cfg.ContribGitHubRepo()
	if !regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(repo) {
		return nil, fmt.Errorf("contrib.github_repo %q is not owner/name", repo)
	}
	progress("Cleaning examples and testing each rule", 10)
	ds := dedupeDrafts(drafts)
	items := make([]autoItem, 0, len(ds))
	for i, d := range ds {
		items = append(items, c.prepareItem(d))
		progress("Cleaning examples and testing each rule", 10+50*(i+1)/len(ds))
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].draft.Title < items[j].draft.Title })
	for i := range items {
		items[i].key = fmt.Sprintf("i%d", i+1)
	}
	decideItems(items)
	pl := ui.ContribPlan{ID: newContribID(), Repo: repo, Actor: actor, At: time.Now().UTC()}
	if cfg.LLM.Enabled {
		if mc := cfg.ModelsConfig(); mc.Validate() == nil {
			pl.Agent = brand.DisplayName + " Agent"
			progress(brand.DisplayName+" Agent is looking for duplicates", 70)
			actx, cancel := context.WithTimeout(ctx, 60*time.Second)
			if err := agentMerge(actx, mc, items); err != nil {
				pl.AgentNote = "the agent could not check for duplicates (" + err.Error() + "); names alone were compared"
			}
			cancel()
			progress(brand.DisplayName+" Agent is writing the summary", 85)
			actx, cancel = context.WithTimeout(ctx, 45*time.Second)
			if s, err := models.SummarizeContribution(actx, mc, batchIndex(sendable(items))); err == nil && s != "" {
				pl.Summary = s
			}
			cancel()
		}
	}
	if pl.Summary == "" {
		pl.Summary = batchSummary(sendable(items))
	}
	for _, it := range items {
		pi := ui.ContribPlanItem{Key: it.key, Title: it.draft.Title, Kind: it.draft.Kind, Source: it.draft.Source,
			Decision: it.decision, Reason: it.reason, Status: it.status, Files: len(it.draft.Files)}
		if it.into != "" {
			for _, t := range items {
				if t.key == it.into {
					pi.Into = t.draft.Title
				}
			}
		}
		switch it.decision {
		case "send":
			pl.Send++
		case "merge":
			pl.Merge++
		default:
			pl.Leave++
		}
		pl.Items = append(pl.Items, pi)
	}
	contribPlans.Lock()
	for id, st := range contribPlans.m {
		if time.Since(st.plan.At) > contribPlanTTL {
			delete(contribPlans.m, id)
		}
	}
	contribPlans.m[pl.ID] = &contribPlanState{plan: pl, items: items}
	contribPlans.Unlock()
	progress("Plan ready", 100)
	out := pl
	return &out, nil
}

// ContribPlan is a plan made by PlanBatch, nil once it expired.
func (c *console) ContribPlan(id string) *ui.ContribPlan {
	contribPlans.Lock()
	defer contribPlans.Unlock()
	st := contribPlans.m[id]
	if st == nil || time.Since(st.plan.At) > contribPlanTTL {
		return nil
	}
	out := st.plan
	return &out
}

// ApplyBatch sends the items of a plan the person kept ticked. With a
// GitHub token that can write to the rules repository (the person's own
// GitHub sign-in, or contrib.token), it opens one pull request as them,
// with every file under contributions/auto-<id>/. Otherwise it builds
// GitHub "propose a file" links, each short enough for GitHub, one per
// part. Either way each part is recorded as a contribution.
func (c *console) ApplyBatch(ctx context.Context, id string, keep map[string]bool, signoff, credit, actor, token string, progress func(step string, pct int)) ([]ui.AutoPart, string, error) {
	if progress == nil {
		progress = func(string, int) {}
	}
	signoff = strings.TrimSpace(signoff)
	if !signOffRe.MatchString(signoff) {
		return nil, "", errors.New("the sign-off must look like: Your Name <you@example.com>")
	}
	contribPlans.Lock()
	st := contribPlans.m[id]
	if st == nil || time.Since(st.plan.At) > contribPlanTTL {
		contribPlans.Unlock()
		return nil, "", errors.New("that plan has expired; press Auto Contribute again")
	}
	if st.plan.Applied {
		contribPlans.Unlock()
		return nil, "", errors.New("this plan was applied already")
	}
	st.plan.Applied = true
	contribPlans.Unlock()
	items := chosenItems(st.items, keep)
	if len(items) == 0 {
		st.plan.Applied = false
		return nil, "", errors.New("nothing is ticked to send")
	}
	cfg := c.current()
	repo := st.plan.Repo
	summary := st.plan.Summary
	if st.plan.Agent != "" && summary != batchSummary(items) {
		summary += "\n\n_Summary written by " + st.plan.Agent + "._"
	}
	if credit != "" {
		summary += "\n\nContributed by " + credit + "."
	}
	var out []ui.AutoPart
	note := ""
	tok := firstNonEmpty(token, cfg.Contrib.Token)
	if tok != "" {
		progress("Opening the pull request on GitHub", 40)
		part, err := c.batchPull(ctx, cfg, repo, tok, items, summary, signoff, actor, credit)
		if err == nil {
			out = []ui.AutoPart{*part}
		} else {
			note = "Could not open the pull request directly (" + err.Error() + "), so GitHub proposal links were made instead."
		}
	} else {
		note = "Sign in with GitHub to have the pull request opened for you; GitHub proposal links were made instead."
	}
	if out == nil {
		progress("Making GitHub proposal links", 60)
		parts, err := c.batchLinks(cfg, repo, items, signoff, actor, credit)
		if err != nil {
			st.plan.Applied = false
			return nil, note, err
		}
		out = parts
	}
	c.RememberContributor(credit, signoff)
	n := 0
	for _, p := range out {
		n += p.Items
	}
	logEvents(c.dataDir, cfg, events.Event{Kind: events.KindContribution, Source: "ui", Actor: actor, Label: "auto",
		Detail: fmt.Sprintf("Auto Contribute: %d item(s) in %d part(s) to %s", n, len(out), repo)})
	progress("Done", 100)
	return out, note, nil
}

// ProposeBatch plans and sends everything in one step (the CLI's
// `rules contribute --all`), keeping the plan's decisions.
func (c *console) ProposeBatch(drafts []ui.ContributionDraft, signoff, actor string) ([]ui.AutoPart, error) {
	ctx := context.Background()
	pl, err := c.PlanBatch(ctx, drafts, actor, nil)
	if err != nil {
		return nil, err
	}
	parts, _, err := c.ApplyBatch(ctx, pl.ID, nil, signoff, "", actor, "", nil)
	return parts, err
}

// chosenItems are the items to send: the ones ticked (all "send" and
// "merge" items when keep is nil), with each kept merge folded into the
// item it duplicates when that one is sent too.
func chosenItems(all []autoItem, keep map[string]bool) []autoItem {
	ticked := func(it autoItem) bool {
		if keep == nil {
			return it.decision != "leave"
		}
		return keep[it.key]
	}
	idx := map[string]int{}
	var out []autoItem
	for _, it := range all {
		if ticked(it) && it.decision != "merge" {
			cp := it
			cp.draft.Files = map[string]string{}
			for p, v := range it.draft.Files {
				cp.draft.Files[p] = v
			}
			idx[it.key] = len(out)
			out = append(out, cp)
		}
	}
	for _, it := range all {
		if !ticked(it) || it.decision != "merge" {
			continue
		}
		if i, ok := idx[it.into]; ok {
			foldInto(&out[i], it)
			continue
		}
		out = append(out, it)
	}
	return out
}

// foldInto adds a duplicate's examples to the item it duplicates. Its own
// check.yaml is left out: the maintainers keep one rule.
func foldInto(dst *autoItem, it autoItem) {
	for p, v := range it.draft.Files {
		if path.Base(p) == "check.yaml" {
			continue
		}
		rel := p
		if i := strings.Index(p, "/"+it.folder+"/"); i >= 0 {
			rel = p[i+len(it.folder)+2:]
		}
		dir, file := path.Split(rel)
		np := path.Join(ruleBase(dst.draft.Files, dst.folder), dir, it.folder+"-"+file)
		dst.draft.Files[np] = v
	}
	dst.draft.Body += "\n\nMerged with a duplicate: " + it.draft.Title + " (" + it.draft.Source + ")."
	dst.merged = append(dst.merged, it.draft.Source)
}

// rulesBase is where rules live in the rules repository; each rule's folder
// sits under pre-merge/<language>/ or runtime/ (layoutDir).
const rulesBase = "rules/v1"

// ruleBase is the folder a draft's rule files are in (…/<folder>), or the
// rules root joined with the folder when the draft has none yet.
func ruleBase(files map[string]string, folder string) string {
	for p := range files {
		if i := strings.Index(p, "/"+folder+"/"); i >= 0 {
			return p[:i+len(folder)+1]
		}
	}
	return path.Join(rulesBase, folder)
}

// sendable are the items the plan sends on their own.
func sendable(items []autoItem) []autoItem {
	var out []autoItem
	for _, it := range items {
		if it.decision == "send" {
			out = append(out, it)
		}
	}
	return out
}

// decideItems leaves out what has nothing to offer and merges items that
// propose the same rule under two names.
func decideItems(items []autoItem) {
	byName := map[string]string{}
	for i := range items {
		it := &items[i]
		it.decision = "send"
		if it.empty {
			it.decision = "leave"
			it.reason = "no code example: the engine has no copy of this repository's code, and an example is what makes it useful"
			continue
		}
		name := ruleName(it.draft.Kind, it.folder)
		if name == "" {
			continue
		}
		if k, ok := byName[name]; ok {
			it.decision, it.into = "merge", k
			it.reason = "the same rule as another item, under a different name"
			continue
		}
		byName[name] = it.key
	}
}

// ruleName is a draft's rule (its folder), normalised so "17.proposed-cache-expiry"
// and "17-cache-expiry" match.
func ruleName(kind, folder string) string {
	if kind != "candidate-rule" && kind != "rule" {
		return ""
	}
	n := strings.ToLower(folder)
	n = strings.NewReplacer(".", "-", "_", "-").Replace(n)
	n = regexp.MustCompile(`^([a-z]*\d+)-`).ReplaceAllString(n, "$1|")
	n = strings.Replace(n, "|proposed-", "|", 1)
	if len(n) > 40 {
		n = n[:40]
	}
	return n
}

// agentMerge asks the agent which of the items still to send propose the
// same rule; only titles, kinds and categories go to the model, no code.
func agentMerge(ctx context.Context, mc models.Config, items []autoItem) error {
	var cands []models.ContribItem
	var keys []string
	for _, it := range items {
		if it.decision != "send" || (it.draft.Kind != "candidate-rule" && it.draft.Kind != "rule") {
			continue
		}
		cands = append(cands, models.ContribItem{ID: len(cands) + 1, Title: it.draft.Title, Kind: it.draft.Kind})
		keys = append(keys, it.key)
	}
	if len(cands) < 2 {
		return nil
	}
	groups, err := models.GroupDuplicates(ctx, mc, cands)
	if err != nil {
		return err
	}
	pos := map[string]int{}
	for i := range items {
		pos[items[i].key] = i
	}
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		first := ""
		for _, n := range g {
			if n < 1 || n > len(keys) {
				continue
			}
			it := &items[pos[keys[n-1]]]
			if it.decision != "send" {
				continue
			}
			if first == "" {
				first = it.key
				continue
			}
			it.decision, it.into = "merge", first
			it.reason = brand.DisplayName + " Agent: the same pattern as another item"
		}
	}
	return nil
}

// batchPull opens one pull request with every item, as the token's owner.
func (c *console) batchPull(ctx context.Context, cfg *config.Config, repo, tok string, items []autoItem, summary, signoff, actor, credit string) (*ui.AutoPart, error) {
	gh := codehost.NewGitHub(cfg.Contrib.API, repo, tok)
	if _, _, err := gh.Check(ctx); err != nil {
		return nil, err
	}
	id := newContribID()
	title := fmt.Sprintf("Auto Contribute: %d item%s", len(items), pluralS(len(items)))
	dir := "contributions/auto-" + id + "/"
	files := map[string]string{dir + "README.md": batchMarkdown(title, items, summary, signoff, false)}
	for _, it := range items {
		for p, v := range it.draft.Files {
			files[dir+strings.TrimPrefix(strings.TrimPrefix(p, rulesBase+"/"), "contributions/")] = v
		}
	}
	body := summary + "\n\nEvery file is under `" + dir + "`; each rule was tested against its examples (see README.md). Tiers are unassigned.\n\n" + brand.DisplayName + " contribution " + id + ".\n\nSigned-off-by: " + signoff
	link, n, err := gh.PullRequest(ctx, "contrib/auto-"+id, title, body, title+"\n\n"+brand.DisplayName+" contribution "+id+".\n\nSigned-off-by: "+signoff, files)
	if err != nil {
		return nil, err
	}
	rec := contribRecord{Contribution: ui.Contribution{ID: id, Kind: "auto", Title: title, Source: "auto", Actor: firstNonEmpty(credit, actor), At: time.Now().UTC(),
		Status: "pull request open", Target: repo, URL: link, PR: n}, Files: len(files), Repo: repo}
	passing := 0
	for _, it := range items {
		rec.Sources = append(rec.Sources, it.draft.Source)
		rec.Sources = append(rec.Sources, it.merged...)
		if it.status == "passes" {
			passing++
		}
	}
	if err := saveContrib(c.dataDir, rec); err != nil {
		return nil, err
	}
	return &ui.AutoPart{ID: id, Title: title, URL: link, Items: len(items), Passing: passing, Pull: true}, nil
}

// batchLinks packs the items into GitHub proposal links short enough for
// GitHub, one per part, each with its own summary.
func (c *console) batchLinks(cfg *config.Config, repo string, items []autoItem, signoff, actor, credit string) ([]ui.AutoPart, error) {
	var parts [][]autoItem
	var tooBig []string
	cur := []autoItem{}
	for _, it := range items {
		try := append(append([]autoItem{}, cur...), it)
		if _, ok := batchLink(repo, try, "probe", 1, 1, signoff); ok {
			cur = try
			continue
		}
		if len(cur) > 0 {
			parts = append(parts, cur)
		}
		cur = []autoItem{it}
		if _, ok := batchLink(repo, cur, "probe", 1, 1, signoff); !ok {
			tooBig = append(tooBig, it.draft.Title)
			cur = []autoItem{}
		}
	}
	if len(cur) > 0 {
		parts = append(parts, cur)
	}
	if len(parts) == 0 {
		return nil, errors.New("each item is too big for a GitHub link: sign in with GitHub so the pull request can be opened directly")
	}
	var out []ui.AutoPart
	for i, p := range parts {
		id := newContribID()
		link, _ := batchLink(repo, p, id, i+1, len(parts), signoff)
		title := partTitle(len(p), i+1, len(parts))
		rec := contribRecord{Contribution: ui.Contribution{ID: id, Kind: "auto", Title: title, Source: "auto", Actor: firstNonEmpty(credit, actor), At: time.Now().UTC(),
			Status: "pull request started on GitHub", Target: repo, URL: link}}
		passing := 0
		for _, it := range p {
			rec.Sources = append(rec.Sources, it.draft.Source)
			rec.Sources = append(rec.Sources, it.merged...)
			rec.Files += len(it.draft.Files)
			if it.status == "passes" {
				passing++
			}
		}
		if err := saveContrib(c.dataDir, rec); err != nil {
			return nil, err
		}
		part := ui.AutoPart{ID: id, Title: title, URL: link, Items: len(p), Passing: passing}
		if i == 0 {
			part.Skipped = tooBig
		}
		out = append(out, part)
	}
	return out, nil
}

func partTitle(n, part, parts int) string {
	t := fmt.Sprintf("Auto Contribute: %d item%s", n, pluralS(n))
	if parts > 1 {
		t += fmt.Sprintf(" (part %d of %d)", part, parts)
	}
	return t
}

// dedupeDrafts merges drafts about the same rule and kind into one item.
func dedupeDrafts(ds []ui.ContributionDraft) []ui.ContributionDraft {
	byKey := map[string]int{}
	var out []ui.ContributionDraft
	for _, d := range ds {
		key := d.Kind + "|" + ruleOf(d)
		if i, ok := byKey[key]; ok && ruleOf(d) != "" {
			for p, v := range d.Files {
				out[i].Files[p] = v
			}
			out[i].Body += "\n\nAlso from " + d.Source + "."
			continue
		}
		cp := d
		cp.Files = map[string]string{}
		for p, v := range d.Files {
			cp.Files[p] = v
		}
		byKey[key] = len(out)
		out = append(out, cp)
	}
	return out
}

// ruleOf is the rule a draft is about (its folder under contributions/).
func ruleOf(d ui.ContributionDraft) string {
	for p := range d.Files {
		if strings.HasPrefix(p, "contributions/") {
			if parts := strings.SplitN(p, "/", 3); len(parts) == 3 {
				return parts[1]
			}
		}
	}
	return strings.TrimPrefix(d.Source, "rule:")
}

// prepareItem cleans a draft's examples and tests the rule it holds. An
// example that cleaning leaves empty (the engine had no copy of the code)
// is rebuilt from the accepted change, when the draft carries one.
func (c *console) prepareItem(d ui.ContributionDraft) autoItem {
	folder := slug(firstNonEmpty(ruleOf(d), strings.TrimPrefix(strings.TrimPrefix(d.Source, "rule:"), "finding:"), d.Kind))
	it := autoItem{folder: folder}
	clean := d
	clean.Files = map[string]string{}
	examples, kept := 0, 0
	for p, v := range d.Files {
		if path.Base(p) == "check.yaml" {
			// Contributed rules keep tier: unassigned; maintainers assign tiers.
			clean.Files[p] = reTier.ReplaceAllString(v, "${1}unassigned")
			continue
		}
		if strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml") {
			clean.Files[p] = models.Redact(v)
			continue
		}
		examples++
		n, ok := neutralise(v)
		if !ok {
			it.notes = append(it.notes, "an example was left out because it could not be cleaned safely; an example is needed")
			continue
		}
		if strings.TrimSpace(n) == "" {
			if before := beforeCode(d.Body); before != "" {
				if n, ok = neutralise(before); ok && strings.TrimSpace(n) != "" {
					it.notes = append(it.notes, "the example is the code before the accepted change")
				}
			}
		}
		if strings.TrimSpace(n) == "" {
			continue
		}
		kept++
		clean.Files[p] = n
	}
	it.empty = examples > 0 && kept == 0
	clean.Body = models.Redact(clean.Body)
	it.draft = inRulesLayout(clean, folder)
	it.status = c.testDraft(it.draft)
	return it
}

// beforeCode is the code before the change in a unified diff inside body:
// its context and removed lines.
func beforeCode(body string) string {
	var b strings.Builder
	in := false
	for _, l := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			in = true
		case !in, strings.HasPrefix(l, "---"), strings.HasPrefix(l, "+++"):
		case strings.HasPrefix(l, "-"), strings.HasPrefix(l, " "):
			b.WriteString(l[1:] + "\n")
		case strings.HasPrefix(l, "+"):
		case strings.TrimSpace(l) == "":
			b.WriteString("\n")
		default:
			in = false
		}
	}
	return strings.TrimSpace(b.String())
}

// testDraft runs a draft's rule against its examples, in a scratch folder.
func (c *console) testDraft(d ui.ContributionDraft) string {
	var rulePath string
	for p := range d.Files {
		if path.Base(p) == "check.yaml" {
			rulePath = path.Dir(p)
		}
	}
	if rulePath == "" || c.eval == nil {
		return "example"
	}
	dir, err := os.MkdirTemp("", "autocontrib-*")
	if err != nil {
		return "needs work"
	}
	defer os.RemoveAll(dir)
	for p, v := range d.Files {
		if !strings.HasPrefix(p, rulePath+"/") {
			continue
		}
		dst := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(p, rulePath+"/")))
		if os.MkdirAll(filepath.Dir(dst), 0o755) != nil || os.WriteFile(dst, []byte(v), 0o644) != nil {
			return "needs work"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if fails := testProposal(ctx, c.eval, dir); len(fails) > 0 {
		return "needs work"
	}
	return "passes"
}

var (
	reComment = regexp.MustCompile(`(?m)^\s*(#|//).*$`)
	reURL     = regexp.MustCompile(`https?://[^\s"'<>]+`)
	reEmail   = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	reString  = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'`)
	reDef     = regexp.MustCompile(`\b(def|class|func|function)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePathLit = regexp.MustCompile(`(/[A-Za-z0-9_.-]+){2,}`)
	reTier    = regexp.MustCompile(`(?m)^(\s*tier:\s*)(pro|community)\b`)
)

// neutralise cleans an example for an open-source repository: comments,
// URLs, e-mail addresses, file paths and string contents are replaced,
// secrets redacted, and the names of the functions and classes it defines
// made generic. Library calls stay, so the rule still matches. It reports
// false when the result still looks like it holds a secret.
func neutralise(code string) (string, bool) {
	s := models.Redact(code)
	s = reComment.ReplaceAllString(s, "")
	s = reURL.ReplaceAllString(s, "https://example.invalid")
	s = reEmail.ReplaceAllString(s, "user@example.invalid")
	s = reString.ReplaceAllStringFunc(s, func(m string) string {
		q := m[:1]
		inner := m[1 : len(m)-1]
		switch {
		case inner == "":
			return m
		case strings.HasPrefix(inner, "https://example.invalid"), inner == "user@example.invalid":
			return m
		case len(inner) <= 12 && regexp.MustCompile(`^[a-z_]+$`).MatchString(inner):
			return m // short keywords such as "GET" or "utf-8" style names keep the example meaningful
		}
		return q + "example" + q
	})
	s = rePathLit.ReplaceAllString(s, "/path/to/file")
	n := 0
	names := map[string]string{}
	for _, m := range reDef.FindAllStringSubmatch(s, -1) {
		if _, ok := names[m[2]]; !ok && !strings.HasPrefix(m[2], "__") {
			n++
			kind := "example_function"
			if m[1] == "class" {
				kind = "ExampleClass"
			}
			names[m[2]] = fmt.Sprintf("%s_%d", kind, n)
		}
	}
	for old, nw := range names {
		s = regexp.MustCompile(`\b`+regexp.QuoteMeta(old)+`\b`).ReplaceAllString(s, nw)
	}
	s = strings.TrimSpace(regexp.MustCompile(`\n{3,}`).ReplaceAllString(s, "\n\n")) + "\n"
	return s, !models.HasPlaceholder(s) || strings.Count(s, "<redacted") < 3
}

// batchIndex is the list of items, for the summary (no code).
func batchIndex(items []autoItem) string {
	var b strings.Builder
	for i, it := range items {
		fmt.Fprintf(&b, "%d. %s (%s): %s\n", i+1, it.draft.Title, it.draft.Kind, it.status)
	}
	return b.String()
}

func batchSummary(items []autoItem) string {
	pass, work := 0, 0
	for _, it := range items {
		switch it.status {
		case "passes":
			pass++
		case "needs work":
			work++
		}
	}
	return fmt.Sprintf("%d contribution%s from %s: %d rule%s pass their examples, %d need work, the rest are examples and reports for existing rules. Tiers are unassigned; maintainers assign them.",
		len(items), pluralS(len(items)), brand.DisplayName, pass, pluralS(pass), work)
}

// batchMarkdown is the description of a batch: its summary, an index
// and, when inline is true, every file.
func batchMarkdown(title string, items []autoItem, summary, signoff string, inline bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\nSigned-off-by: %s\n\n## Index\n\n| # | Contribution | Kind | Examples |\n|---|---|---|---|\n", title, summary, signoff)
	for i, it := range items {
		fmt.Fprintf(&b, "| %d | %s | `%s` | %s |\n", i+1, strings.ReplaceAll(it.draft.Title, "|", "/"), it.draft.Kind, it.status)
	}
	for i, it := range items {
		fmt.Fprintf(&b, "\n---\n\n## %d. %s\n\n%s\n\nKind: `%s` · Source: `%s` · Tier: `unassigned` · Examples: %s\n", i+1, it.draft.Title, strings.TrimSpace(it.draft.Body), it.draft.Kind, it.draft.Source, it.status)
		for _, n := range it.notes {
			fmt.Fprintf(&b, "\n> %s\n", n)
		}
		if !inline {
			continue
		}
		paths := make([]string, 0, len(it.draft.Files))
		for p := range it.draft.Files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			lang := strings.TrimPrefix(filepath.Ext(p), ".")
			if lang == "yml" {
				lang = "yaml"
			}
			fmt.Fprintf(&b, "\n### `%s`\n\n````%s\n%s\n````\n", p, lang, strings.TrimRight(it.draft.Files[p], "\n"))
		}
	}
	return b.String()
}

// batchLink builds one part's GitHub proposal link, with a summary of that
// part only; ok is false when it is too long for GitHub.
func batchLink(repo string, items []autoItem, id string, part, parts int, signoff string) (string, bool) {
	title := partTitle(len(items), part, parts)
	md := batchMarkdown(title, items, batchSummary(items), signoff, true)
	file := "contributions/auto-" + id + ".md"
	msg := title + "\n\n" + brand.DisplayName + " contribution " + id + ".\n\nSigned-off-by: " + signoff
	q := url.Values{"filename": {file}, "value": {md}, "message": {msg}}
	link := "https://github.com/" + repo + "/new/main?" + q.Encode()
	return link, len(link) <= maxProposeURL
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
