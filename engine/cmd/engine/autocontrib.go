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
	"time"

	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/ui"
)

// Auto Contribute (owner, 2026-11-17): one click on the Contributions page
// sends everything not yet sent as one contribution to the rules repository,
// through the same GitHub "propose a new file" page as Create PR: GitHub
// opens it in the person's own account, they press Propose changes and
// Create pull request, and maintainers review it. Each rule is tested
// against its examples and marked; every example is cleaned first, because
// contributions are open source. Too big for one GitHub page, it is split
// into parts.

// autoItem is one prepared item of a batch.
type autoItem struct {
	draft  ui.ContributionDraft
	folder string
	status string // passes, needs work, example (no rule to test)
	notes  []string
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

// ProposeBatch prepares the drafts, tests them and builds the GitHub
// proposal links, one per part, recording each as a contribution.
func (c *console) ProposeBatch(drafts []ui.ContributionDraft, signoff, actor string) ([]ui.AutoPart, error) {
	signoff = strings.TrimSpace(signoff)
	if !signOffRe.MatchString(signoff) {
		return nil, errors.New("the sign-off must look like: Your Name <you@example.com>")
	}
	if len(drafts) == 0 {
		return nil, errors.New("nothing to contribute: everything has been sent already")
	}
	cfg := c.current()
	repo := cfg.ContribGitHubRepo()
	if !regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(repo) {
		return nil, fmt.Errorf("contrib.github_repo %q is not owner/name", repo)
	}
	items := c.prepareBatch(dedupeDrafts(drafts))
	summary := batchSummary(items)
	if cfg.LLM.Enabled {
		if mc := cfg.ModelsConfig(); mc.Validate() == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			if s, err := models.SummarizeContribution(ctx, mc, batchIndex(items)); err == nil && s != "" {
				summary = s + "\n\n_Summary written by " + brand.DisplayName + " Agent._"
			}
			cancel()
		}
	}

	// Pack the items into parts that each fit in one GitHub link.
	var parts [][]autoItem
	var tooBig []string
	cur := []autoItem{}
	for _, it := range items {
		try := append(append([]autoItem{}, cur...), it)
		if _, ok := batchLink(repo, try, summary, signoff, "probe", 1, 1); ok {
			cur = try
			continue
		}
		if len(cur) == 0 {
			tooBig = append(tooBig, it.draft.Title)
			continue
		}
		parts = append(parts, cur)
		cur = []autoItem{it}
		if _, ok := batchLink(repo, cur, summary, signoff, "probe", 1, 1); !ok {
			tooBig = append(tooBig, it.draft.Title)
			cur = []autoItem{}
		}
	}
	if len(cur) > 0 {
		parts = append(parts, cur)
	}
	if len(parts) == 0 {
		return nil, errors.New("each item is too big for a GitHub link; contribute them one by one and save them as files")
	}
	var out []ui.AutoPart
	for i, p := range parts {
		id := newContribID()
		link, _ := batchLink(repo, p, summary, signoff, id, i+1, len(parts))
		title := fmt.Sprintf("Auto Contribute: %d item%s", len(p), pluralS(len(p)))
		if len(parts) > 1 {
			title += fmt.Sprintf(" (part %d of %d)", i+1, len(parts))
		}
		rec := contribRecord{Contribution: ui.Contribution{ID: id, Kind: "auto", Title: title, Source: "auto", Actor: actor, At: time.Now().UTC(),
			Status: "pull request started on GitHub", Target: repo, URL: link}}
		passing := 0
		for _, it := range p {
			rec.Sources = append(rec.Sources, it.draft.Source)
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
	if _, saved := c.SavedContributor(); saved != signoff {
		c.RememberContributor("", signoff) // the credit follows the new sign-off's name
	}
	logEvents(c.dataDir, cfg, events.Event{Kind: events.KindContribution, Source: "ui", Actor: actor, Label: "auto",
		Detail: fmt.Sprintf("Auto Contribute: %d item(s) in %d part(s) to %s", len(items)-len(tooBig), len(parts), repo)})
	return out, nil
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

// prepareBatch cleans each draft's examples and tests the rules it holds.
func (c *console) prepareBatch(ds []ui.ContributionDraft) []autoItem {
	out := make([]autoItem, 0, len(ds))
	for _, d := range ds {
		folder := slug(firstNonEmpty(ruleOf(d), strings.TrimPrefix(strings.TrimPrefix(d.Source, "rule:"), "finding:"), d.Kind))
		it := autoItem{folder: folder}
		clean := d
		clean.Files = map[string]string{}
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
			n, ok := neutralise(v)
			if !ok {
				it.notes = append(it.notes, "an example was left out because it could not be cleaned safely; an example is needed")
				continue
			}
			clean.Files[p] = n
		}
		clean.Body = models.Redact(clean.Body)
		it.draft = inRulesLayout(clean, folder)
		it.status = c.testDraft(it.draft)
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].draft.Title < out[j].draft.Title })
	return out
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

// batchLink builds one part's GitHub proposal link; ok is false when it is
// too long for one link.
func batchLink(repo string, items []autoItem, summary, signoff, id string, part, parts int) (string, bool) {
	var b strings.Builder
	title := fmt.Sprintf("Auto Contribute: %d item%s", len(items), pluralS(len(items)))
	if parts > 1 {
		title += fmt.Sprintf(" (part %d of %d)", part, parts)
	}
	fmt.Fprintf(&b, "# %s\n\n%s\n\nSigned-off-by: %s\n\n## Index\n\n| # | Contribution | Kind | Examples |\n|---|---|---|---|\n", title, summary, signoff)
	for i, it := range items {
		fmt.Fprintf(&b, "| %d | %s | `%s` | %s |\n", i+1, strings.ReplaceAll(it.draft.Title, "|", "/"), it.draft.Kind, it.status)
	}
	for i, it := range items {
		fmt.Fprintf(&b, "\n---\n\n## %d. %s\n\n%s\n\nKind: `%s` · Source: `%s` · Tier: `unassigned` · Examples: %s\n", i+1, it.draft.Title, strings.TrimSpace(it.draft.Body), it.draft.Kind, it.draft.Source, it.status)
		for _, n := range it.notes {
			fmt.Fprintf(&b, "\n> %s\n", n)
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
	file := "contributions/auto-" + id + ".md"
	msg := title + "\n\n" + brand.DisplayName + " contribution " + id + ".\n\nSigned-off-by: " + signoff
	q := url.Values{"filename": {file}, "value": {b.String()}, "message": {msg}}
	link := "https://github.com/" + repo + "/new/main?" + q.Encode()
	return link, len(link) <= maxProposeURL
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
