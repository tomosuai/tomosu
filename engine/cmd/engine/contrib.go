// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Integrations and contributions for the console, and `rules contribute`.
//
// Contributions: a rejected finding (false positive, wrong
// fix) or one of the user's rules becomes a contribution. The user reviews
// and edits exactly what is sent, signs off (DCO), and it goes as a pull
// request to the configured rules repository or is saved as a bundle. Nothing
// is sent automatically. Contributed rules arrive as tier unassigned; the
// maintainers review them and set the tier.

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/tomosuai/tomosu/engine/codehost"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/state"
	"github.com/tomosuai/tomosu/engine/ui"
)

// --- integrations ---

func ciSnippets() map[string][2]string {
	img := brand.ContainerRegistry + "/" + brand.BinaryName + ":latest"
	b := brand.BinaryName
	return map[string][2]string{
		"github": {".github/workflows/reliability.yml", fmt.Sprintf(`name: reliability
on:
  pull_request:
  push:
    branches: [main]
permissions:
  contents: read
  pull-requests: write      # the summary comment
  security-events: write    # SARIF in code scanning
jobs:
  scan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      - uses: %s/%s/action@main
        with:
          mode: scan
`, brand.Org, brand.Repo)},
		"gitlab": {".gitlab-ci.yml", fmt.Sprintf(`reliability:
  stage: test
  image: { name: %s, entrypoint: [""] }
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
  script:
    - %s scan . --format gitlab --out gl-code-quality-report.json || true
    - %s scan . --format json --out results.json || true
    - %s publish --to gitlab --report results.json   # needs GITLAB_TOKEN (project access token, api scope)
  artifacts:
    reports:
      codequality: gl-code-quality-report.json
`, img, b, b, b)},
		"bitbucket": {"bitbucket-pipelines.yml", fmt.Sprintf(`pipelines:
  pull-requests:
    '**':
      - step:
          name: reliability
          image: %s
          script:
            - %s scan . --format json --out results.json || true
            - %s publish --to bitbucket --report results.json   # needs BITBUCKET_TOKEN (repository access token: pull requests write)
`, img, b, b)},
	}
}

func (c *console) Integrations() []ui.Integration {
	cfg := c.current()
	sn := ciSnippets()
	last := map[string]string{}
	if c.evlog != nil {
		es, _ := c.evlog.Query(events.Filter{Kinds: []string{events.KindPublish}, Limit: 50})
		for _, e := range es {
			if _, ok := last[e.Label]; !ok {
				last[e.Label] = e.At.Local().Format("2006-01-02 15:04") + " · " + firstNonEmpty(e.Repo, "") + fmt.Sprintf(" · %d finding(s)", e.Count)
			}
		}
	}
	mk := func(host, name, reports string, hs config.HostSettings, std string) ui.Integration {
		return ui.Integration{Host: host, Name: name, Repo: hs.Repo, TokenVar: config.KeyEnv("integrations."+host+".token") + " (or " + std + " in CI)",
			TokenSet: hostToken(cfg, host) != "", Configured: hs.Repo != "", Reports: reports, SnippetFile: sn[host][0], Snippet: sn[host][1], LastActivity: last[host]}
	}
	return []ui.Integration{
		mk("github", "GitHub", "a pull request comment updated in place, and SARIF in code scanning (the GitHub Action)", cfg.Integrations.GitHub, "GITHUB_TOKEN"),
		mk("gitlab", "GitLab", "a merge request comment updated in place, and the Code Quality report (scan --format gitlab)", cfg.Integrations.GitLab, "GITLAB_TOKEN"),
		mk("bitbucket", "Bitbucket", "a pull request comment updated in place, and a Code Insights report with one annotation per finding", cfg.Integrations.Bitbucket, "BITBUCKET_TOKEN"),
	}
}

func (c *console) TestIntegration(host string) (string, error) {
	t, err := resolveHost(host, "", "", "", 0, c.current())
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	public, desc, err := t.host.Check(ctx)
	if err != nil {
		return "", err
	}
	msg := "Connected to " + desc + "."
	if public {
		msg += " It is public: comments there never include runtime evidence."
	}
	return msg, nil
}

// --- contributions ---

type contribRecord struct {
	ui.Contribution
	Files int    `json:"files"`
	Repo  string `json:"repo,omitempty"`
}

func contribDir(dataDir string) string { return filepath.Join(dataDir, "contributions") }

// The index of contributions lives in the engine's state database (table
// contributions): rows are only added, the last row for an id is its current
// state. A contributions/index.jsonl from an older version is imported once.
func contribDB(dataDir string) *state.DB {
	db, err := state.Open(dataDir)
	if err != nil {
		return nil
	}
	_ = db.Import("contributions", filepath.Join(contribDir(dataDir), "index.jsonl"), func(tx *sql.Tx, b []byte) error {
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(make([]byte, 64*1024), 4<<20)
		for sc.Scan() {
			var r contribRecord
			if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == "" {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO contributions(data) VALUES(?)`, sc.Text()); err != nil {
				return err
			}
		}
		return sc.Err()
	})
	return db
}

func loadContribs(dataDir string) []contribRecord {
	db := contribDB(dataDir)
	if db == nil {
		return nil
	}
	rows, err := db.Query(`SELECT data FROM contributions ORDER BY id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	byID := map[string]contribRecord{}
	var order []string
	for rows.Next() {
		var d string
		var r contribRecord
		if rows.Scan(&d) == nil && json.Unmarshal([]byte(d), &r) == nil && r.ID != "" {
			if _, ok := byID[r.ID]; !ok {
				order = append(order, r.ID)
			}
			byID[r.ID] = r
		}
	}
	out := make([]contribRecord, 0, len(order))
	for i := len(order) - 1; i >= 0; i-- {
		out = append(out, byID[order[i]])
	}
	return out
}

func saveContrib(dataDir string, r contribRecord) error {
	db := contribDB(dataDir)
	if db == nil {
		return errors.New("the engine's state database could not be opened")
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO contributions(data) VALUES(?)`, string(b))
	return err
}

func (c *console) Contributions() []ui.Contribution {
	cfg := c.current()
	var out []ui.Contribution
	refreshed := 0
	for _, r := range loadContribs(c.dataDir) {
		// Keep the status of open pull requests current, a few at a time.
		if r.PR > 0 && r.Status == "pull request open" && refreshed < 5 {
			refreshed++
			if tok := firstNonEmpty(cfg.Contrib.Token, os.Getenv("GITHUB_TOKEN")); tok != "" {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if st, err := codehost.NewGitHub(cfg.Contrib.API, r.Repo, tok).PullState(ctx, r.PR); err == nil && st != "open" {
					r.Status = "pull request " + st
					_ = saveContrib(c.dataDir, r)
				}
				cancel()
			}
		}
		out = append(out, r.Contribution)
	}
	return out
}

var signOffRe = regexp.MustCompile(`^[^<>]+ <[^<>@\s]+@[^<>\s]+>$`)

// prepareRule builds the draft for one of the user's rules.
func prepareRule(dataDir string, id string, target string) (*ui.ContributionDraft, error) {
	var dir string
	for _, root := range []string{filepath.Join(dataDir, "custom-rules"), filepath.Join(dataDir, "proposed-rules")} {
		if _, err := os.Stat(filepath.Join(root, id, "check.yaml")); err == nil {
			dir = filepath.Join(root, id)
			break
		}
	}
	if dir == "" {
		return nil, fmt.Errorf("%s is not one of your custom or proposed rules", id)
	}
	set, err := rules.LoadPaths(filepath.Join(dir, "check.yaml"))
	if err != nil {
		return nil, err
	}
	d := &ui.ContributionDraft{Source: "rule:" + id, Kind: "rule", Target: target, Files: map[string]string{}}
	for _, ch := range set.Sorted() {
		if ch.Tier == rules.TierPro {
			return nil, errors.New("Pro rules cannot be contributed")
		}
		ch.Tier, ch.Contributor = rules.TierUnassigned, "community contributor"
		d.Title = "New rule: " + ch.Name + " (" + ch.ID + ")"
		d.Body = fmt.Sprintf("Proposes rule %s (category %s).\n\nWhat goes wrong in production: %s\n\nThe fix: %s\n\nPlease add the public sources for the failure it prevents (CONTRIBUTING).", ch.ID, ch.Category, ch.Risk, ch.Remediation.Summary)
		b, _ := yaml.Marshal(map[string]any{"checks": []*rules.Check{ch}})
		d.Files["contributions/"+id+"/check.yaml"] = string(b)
	}
	_ = filepath.WalkDir(filepath.Join(dir, "tests"), func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if b, err := os.ReadFile(p); err == nil && len(b) < 64*1024 {
			d.Files["contributions/"+id+"/"+filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return d, nil
}

func (c *console) PrepareContribution(source string) (*ui.ContributionDraft, error) {
	cfg := c.current()
	target := firstNonEmpty(cfg.Contrib.Repo, "bundle")
	kind, id, _ := strings.Cut(source, ":")
	switch kind {
	case "rule":
		return prepareRule(c.dataDir, id, target)
	case "finding":
		it, err := c.recs.Get(context.Background(), id)
		if err != nil || it == nil {
			return nil, fmt.Errorf("no finding %s", id)
		}
		reason := ""
		if it.Reaction != nil && it.Reaction.Reaction == graph.ReactionRejected {
			reason = it.Reaction.Reason
		}
		return findingDraft(it.Finding, reason, c.codeAround(it.Location.Repo, it.Location.File, it.Location.StartLine), target), nil
	}
	return nil, errors.New("start from a finding (finding:<id>) or one of your rules (rule:<id>)")
}

// findingDraft is the contribution a rejected finding becomes: a wrong-fix
// report, or a negative example for its check. code is the example, for the
// user to neutralise.
func findingDraft(f finding.Finding, reason, code, target string) *ui.ContributionDraft {
	d := &ui.ContributionDraft{Source: "finding:" + f.ID, Target: target, Files: map[string]string{}}
	dir := "contributions/" + f.CheckID + "/"
	ext := filepath.Ext(f.Location.File)
	// What the model produced and someone accepted goes upstream as a
	// proposal, not as a complaint about an existing check.
	switch ui.ModelKind(f) {
	case "candidate-rule":
		return candidateRuleDraft(f, code, target)
	case "fix-template":
		d.Kind, d.Title = "fix-template", "Fix template for "+f.CheckID
		d.Body = "This check has no drop-in fix, so the model wrote one and a person accepted it. That is the evidence for writing a template, so every install gets the fix without a model.\n\nCheck: " + f.CheckID + "\nCategory: " + f.Category
		if f.Fix != nil && f.Fix.Patch != "" {
			d.Body += "\n\nThe change that was accepted:\n\n" + f.Fix.Patch
		}
		d.Body += "\nNeutralise the example below before sending."
		d.Files[dir+"tests/fixes/"+f.ID+ext] = code
		return d
	}
	switch reason {
	case "fix-wrong":
		d.Kind, d.Title = "precision-report", "Wrong fix: "+f.CheckID
		d.Body = "The fix this check proposed was wrong for this code. Explain why, and what the right fix is."
		d.Files[dir+"tests/fixes/"+f.ID+ext] = code
	default:
		d.Kind, d.Title = "negative-example", "False positive: "+f.CheckID
		d.Body = "This check flagged code that is fine (reason: " + firstNonEmpty(reason, "not given") + "). The example below should be a negative example: the check must not flag it. Explain why the code is safe."
		d.Files[dir+"tests/negative/"+f.ID+ext] = code
	}
	d.Body += "\n\nCheck: " + f.CheckID + "\nCategory: " + f.Category
	return d
}

// codeLines returns lines around line in src, marked for the user to
// neutralise before sending.
func codeLines(src []byte, line int) string {
	head := "# Replace names, URLs and anything specific to your code with neutral examples before sending.\n"
	if src == nil {
		return head + "# (No source for this repository here; paste a minimal example.)\n"
	}
	lines := strings.Split(string(src), "\n")
	lo, hi := max(line-15, 1), min(line+15, len(lines))
	if lo > hi {
		return head
	}
	return head + strings.Join(lines[lo-1:hi], "\n") + "\n"
}

// codeAround returns lines around a location from the repository's source
// folder, marked for the user to neutralise before sending.
func (c *console) codeAround(repo, file string, line int) string {
	root := ""
	if c.recs != nil {
		root = c.recs.Source(repo)
	}
	head := "# Replace names, URLs and anything specific to your code with neutral examples before sending.\n"
	if root == "" {
		return head + "# (The engine has no source folder for this repository; paste a minimal example here.)\n"
	}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		return head
	}
	lines := strings.Split(string(b), "\n")
	lo, hi := max(line-15, 1), min(line+15, len(lines))
	return head + strings.Join(lines[lo-1:hi], "\n") + "\n"
}

func newContribID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "c-" + hex.EncodeToString(b[:])
}

// submitContribution sends or saves a reviewed draft.
func submitContribution(ctx context.Context, dataDir string, cfg *config.Config, d ui.ContributionDraft, actor string) (*contribRecord, error) {
	d.SignOff = strings.TrimSpace(d.SignOff)
	if !signOffRe.MatchString(d.SignOff) {
		return nil, errors.New("the sign-off must look like: Your Name <you@example.com>")
	}
	if len(d.Files) == 0 {
		return nil, errors.New("nothing to send")
	}
	total := 0
	for p, content := range d.Files {
		if strings.Contains(p, "..") || strings.HasPrefix(p, "/") {
			return nil, fmt.Errorf("bad file path %q", p)
		}
		if strings.Contains(p, "check.yaml") && regexp.MustCompile(`(?m)^\s*tier:\s*(pro|community)\b`).MatchString(content) {
			return nil, errors.New("contributed rules keep tier: unassigned; the maintainers assign tiers")
		}
		total += len(content)
	}
	if total > 1<<20 {
		return nil, errors.New("a contribution is limited to 1 MB")
	}
	rec := &contribRecord{Contribution: ui.Contribution{ID: newContribID(), Kind: d.Kind, Title: d.Title, Source: d.Source, Actor: firstNonEmpty(d.Credit, actor), At: time.Now().UTC()}, Files: len(d.Files)}
	body := strings.TrimSpace(d.Body)
	if d.Credit != "" {
		body += "\n\nContributed by " + d.Credit + "."
	}
	body += "\n\nSigned-off-by: " + d.SignOff
	target := strings.TrimSpace(d.Target)
	if target == "" || target == "bundle" {
		path := filepath.Join(contribDir(dataDir), rec.ID+".tar.gz")
		if err := writeBundle(path, d.Files, body); err != nil {
			return nil, err
		}
		rec.Status, rec.Target = "saved as a bundle", path
	} else {
		tok := firstNonEmpty(cfg.Contrib.Token, os.Getenv("GITHUB_TOKEN"))
		if tok == "" {
			return nil, fmt.Errorf("no token for %s: set %s in Settings, or choose \"bundle\"", target, config.KeyEnv("contrib.token"))
		}
		gh := codehost.NewGitHub(cfg.Contrib.API, target, tok)
		// The rules repository is public now that the community rules are open; a
		// contribution still starts as tier unassigned and maintainers decide.
		if _, _, err := gh.Check(ctx); err != nil {
			return nil, fmt.Errorf("checking %s: %v", target, err)
		}
		url, n, err := gh.PullRequest(ctx, "contrib/"+rec.ID, d.Title, body, d.Title+"\n\nSigned-off-by: "+d.SignOff, d.Files)
		if err != nil {
			return nil, fmt.Errorf("opening the pull request on %s: %v", target, err)
		}
		rec.Status, rec.Target, rec.URL, rec.PR, rec.Repo = "pull request open", target, url, n, target
	}
	if err := saveContrib(dataDir, *rec); err != nil {
		return nil, err
	}
	logEvents(dataDir, cfg, events.Event{Kind: events.KindContribution, Source: "ui", Actor: actor, Label: rec.Kind, Detail: rec.Status + " " + rec.Target})
	return rec, nil
}

func writeBundle(path string, files map[string]string, body string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	all := map[string]string{"CONTRIBUTION.md": body + "\n"}
	for p, c := range files {
		all[p] = c
	}
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(all[n])), ModTime: time.Now()}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, all[n]); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func (c *console) SubmitContribution(d ui.ContributionDraft, actor string) (*ui.Contribution, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rec, err := submitContribution(ctx, c.dataDir, c.current(), d, actor)
	if err != nil {
		return nil, err
	}
	return &rec.Contribution, nil
}

// `rules contribute <rule-id>`: the same flow from the command line. It prints
// exactly what would be sent and sends only with --yes.
func rulesContribute(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("rules contribute", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	signoff := fs.String("signoff", "", "your DCO sign-off: \"Name <email>\" (required to send)")
	target := fs.String("target", "", "rules repository owner/name, or bundle (default: contrib.repo, else bundle)")
	credit := fs.String("credit", "", "name to credit as contributor")
	yes := fs.Bool("yes", false, "send it (without --yes, only show what would be sent)")
	engine := fs.String("engine", "", "running engine the finding is in (for finding:<id>)")
	token := fs.String("token", "", "the engine's UI token, to send through it (env "+brand.Env("UI_TOKEN")+")")
	repo := fs.String("repo", "", "repository name, so finding ids match (for finding:<id> from a checkout)")
	rulesFlag := fs.String("rules", "", "rules directory or signed bundle (for finding:<id> from a checkout)")
	reason := fs.String("reason", "", "why it was rejected, when not recorded: "+strings.Join(graph.RejectReasons, ", "))
	all := fs.Bool("all", false, "Auto Contribute: everything not yet sent, as one contribution through the running engine (--engine)")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if *all {
		return contributeAll(out, *engine, firstNonEmpty(*token, os.Getenv(brand.Env("UI_TOKEN"))), *signoff)
	}
	if len(pos) < 1 || len(pos) > 2 || (len(pos) == 2 && !strings.HasPrefix(pos[0], "finding:")) {
		return usageError{"usage: rules contribute <rule-id> | finding:<id> [path] --signoff \"Name <email>\" [--target owner/repo|bundle] [--engine URL] [--yes] | --all --engine URL [--signoff \"Name <email>\"]"}
	}
	if strings.HasPrefix(pos[0], "finding:") {
		return contributeFinding(out, errw, ef, *cf, strings.TrimPrefix(pos[0], "finding:"), pos[1:], contribFlags{signoff: *signoff, target: *target,
			credit: *credit, yes: *yes, engine: *engine, token: *token, repo: *repo, rules: *rulesFlag, reason: *reason})
	}
	if _, err := agentConfig(fs, *cf, errw); err != nil {
		return err
	}
	cfg, _ := loadConfig(*cf, false, io.Discard)
	if cfg == nil {
		wd, _ := os.Getwd()
		cfg = config.Default(wd)
	}
	d, err := prepareRule(ef.dir(), strings.TrimPrefix(pos[0], "rule:"), firstNonEmpty(*target, cfg.Contrib.Repo, "bundle"))
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	d.SignOff, d.Credit = *signoff, *credit
	fmt.Fprintf(out, "Contribution: %s\nTo: %s\n\n%s\n\nFiles:\n", d.Title, d.Target, d.Body)
	names := make([]string, 0, len(d.Files))
	for n := range d.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(out, "--- %s\n%s\n", n, d.Files[n])
	}
	if !*yes {
		fmt.Fprintln(out, "Nothing was sent. Edit the rule folder to neutralise the examples, then run again with --yes and --signoff.")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rec, err := submitContribution(ctx, ef.dir(), cfg, *d, "cli")
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	fmt.Fprintf(out, "%s: %s %s\n", rec.ID, rec.Status, firstNonEmpty(rec.URL, rec.Target))
	return nil
}

// candidateRuleDraft turns a pattern the model found, and a person then
// accepted, into the same shape a rule contribution has: a check.yaml with
// the parts that can be known filled in, and the code it was found in as a
// positive example. The detection logic is the one part a model cannot be
// trusted to write, so it is left as an explicit TODO rather than a guess
// that would look authoritative; CI would reject a rule that does not pass
// its own examples anyway.
func candidateRuleDraft(f finding.Finding, code, target string) *ui.ContributionDraft {
	name := firstNonEmpty(f.Title, f.CheckID)
	id := proposedRuleID(f)
	d := &ui.ContributionDraft{Source: "finding:" + f.ID, Kind: "candidate-rule", Target: target,
		Title: "New rule: " + name + " (" + id + ")", Files: map[string]string{}}
	ch := &rules.Check{
		ID: id, Category: firstNonEmpty(f.Category, "TODO"), Kind: rules.KindPreMerge, Name: name,
		Version: 1, Tier: rules.TierUnassigned, Status: rules.StatusCandidate, Contributor: "community contributor",
		Scope:  rules.Scope{Languages: languagesOf(f.Location.File)},
		Detect: &rules.Detect{Analyzer: "cel", Target: "call", Condition: "// TODO: the condition that matches this pattern, over the indexed facts"},
		Risk:   f.Risk,
		Remediation: rules.Remediation{
			Summary:      fixGuidance(f),
			BehaviorNote: "TODO: state any behaviour this fix changes.",
		},
		Weight: 0.5,
		Notes:  "Proposed from a pattern model assist found where no rule matched, and a person accepted.",
	}
	b, _ := yaml.Marshal(map[string]any{"checks": []*rules.Check{ch}})
	d.Files["contributions/"+id+"/check.yaml"] = string(b)
	d.Files["contributions/"+id+"/tests/positive/example"+filepath.Ext(f.Location.File)] = code

	d.Body = "No rule matched this code. Model assist named the pattern and a person accepted the finding, so it may be worth a deterministic rule.\n\n" +
		"Pattern: " + name + "\nCategory: " + firstNonEmpty(f.Category, "(not known)") + "\nRisk: " + f.Risk
	if f.Model != nil && len(f.Model.Grounding) > 0 {
		d.Body += "\n\nGrounded in these indexed facts:\n  - " + strings.Join(f.Model.Grounding, "\n  - ")
	}
	if f.Fix != nil && f.Fix.Patch != "" {
		d.Body += "\n\nThe change that was accepted:\n\n" + f.Fix.Patch
	}
	d.Body += "\n\nTwo things to finish before this can be merged: the detect.condition in check.yaml, and a negative example the rule must not flag. " +
		"Neutralise the positive example first — replace names, URLs and anything specific to your code."
	return d
}

// proposedRuleID is a readable id for a proposed rule: the category and a
// short name, so it sorts beside the rules it belongs with.
func proposedRuleID(f finding.Finding) string {
	slug := strings.TrimPrefix(f.CheckID, finding.AICheckPrefix)
	if t := strings.ToLower(firstNonEmpty(f.Title, "")); t != "" {
		slug = t
	}
	keep := func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r == ' ', r == '_', r == '-', r == '.':
			return '-'
		}
		return -1
	}
	slug = strings.Trim(strings.Map(keep, strings.ToLower(slug)), "-")
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	if slug == "" {
		slug = "proposed"
	}
	if c := f.Category; c != "" {
		return c + "." + slug
	}
	return slug
}

// languagesOf names the language a file is written in, for a rule's scope.
func languagesOf(file string) []string {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".py":
		return []string{"python"}
	case ".js", ".mjs", ".cjs", ".jsx":
		return []string{"javascript"}
	case ".ts", ".tsx", ".mts", ".cts":
		return []string{"javascript", "typescript"}
	case ".go":
		return []string{"go"}
	case ".rs":
		return []string{"rust"}
	}
	return nil
}

// fixGuidance is a finding's written remediation, whatever form it took.
func fixGuidance(f finding.Finding) string {
	if f.Fix == nil {
		return "TODO: what to do about it."
	}
	if f.Fix.Guidance != "" {
		return f.Fix.Guidance
	}
	return "TODO: what to do about it."
}

// maxProposeURL is the longest prefilled GitHub link built: GitHub answers
// longer ones with "Your request URL is too long" (about 8 KB). A bigger
// contribution goes as a pull request opened directly (Auto Contribute) or
// is saved as a bundle.
const maxProposeURL = 7800

// ProposeOnGitHub turns a reviewed draft into a link to GitHub's "propose a
// new file" page on the rules repository (contrib.github_repo), prefilled
// with one file that holds the description, the sign-off and every file of
// the contribution. GitHub then forks the repository and opens the pull
// request in the contributor's own account; no token is involved. The
// contribution is recorded here with that link.
func (c *console) ProposeOnGitHub(d ui.ContributionDraft, actor string) (string, *ui.Contribution, error) {
	cfg := c.current()
	id := newContribID()
	link, err := proposeLink(cfg.ContribGitHubRepo(), d, c.contribRuleDir(d.Source), id)
	if err != nil {
		return "", nil, err
	}
	rec := contribRecord{Contribution: ui.Contribution{ID: id, Kind: d.Kind, Title: d.Title, Source: d.Source,
		Actor: firstNonEmpty(d.Credit, actor), At: time.Now().UTC(), Status: "pull request started on GitHub", Target: cfg.ContribGitHubRepo(), URL: link}, Files: len(d.Files)}
	if err := saveContrib(c.dataDir, rec); err != nil {
		return "", nil, err
	}
	logEvents(c.dataDir, cfg, events.Event{Kind: events.KindContribution, Source: "ui", Actor: actor, Label: rec.Kind, Detail: rec.Status + " " + rec.Target})
	return link, &rec.Contribution, nil
}

// proposeLink builds the prefilled GitHub link for a draft. The file goes
// straight into the repository's contributions folder, and the commit
// message carries the contribution's id, which GitHub copies into the pull
// request's description, so the engine can find the pull request later.
func proposeLink(repo string, d ui.ContributionDraft, ruleDir, id string) (string, error) {
	d.SignOff = strings.TrimSpace(d.SignOff)
	if !signOffRe.MatchString(d.SignOff) {
		return "", errors.New("the sign-off must look like: Your Name <you@example.com>")
	}
	if len(d.Files) == 0 {
		return "", errors.New("nothing to send")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(repo) {
		return "", fmt.Errorf("contrib.github_repo %q is not owner/name", repo)
	}
	for p, content := range d.Files {
		if strings.Contains(p, "..") || strings.HasPrefix(p, "/") {
			return "", fmt.Errorf("bad file path %q", p)
		}
		if strings.Contains(p, "check.yaml") && regexp.MustCompile(`(?m)^\s*tier:\s*(pro|community)\b`).MatchString(content) {
			return "", errors.New("contributed rules keep tier: unassigned; the maintainers assign tiers")
		}
	}
	if ruleDir == "" {
		ruleDir = slug(firstNonEmpty(strings.TrimPrefix(strings.TrimPrefix(d.Source, "rule:"), "finding:"), d.Kind))
	}
	d = inRulesLayout(d, ruleDir)
	md := proposalMarkdown(d)
	path := "contributions/" + ruleDir + "-" + firstNonEmpty(d.Kind, "contribution") + "-" + id + ".md"
	msg := d.Title + "\n\n" + brand.DisplayName + " contribution " + id + ".\n\nSigned-off-by: " + d.SignOff
	q := url.Values{"filename": {path}, "value": {md}, "message": {msg}}
	link := "https://github.com/" + repo + "/new/main?" + q.Encode()
	if len(link) > maxProposeURL {
		return "", errors.New("this contribution is too big for a GitHub link (GitHub refuses links over about 8,000 characters); use Auto Contribute, which opens the pull request directly when you are signed in with GitHub, or save it as a file (bundle)")
	}
	return link, nil
}

// proposalMarkdown is the one file a GitHub proposal carries: what it is,
// the sign-off, and each file under its path, for the maintainers to put
// in place.
func proposalMarkdown(d ui.ContributionDraft) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", d.Title, strings.TrimSpace(d.Body))
	if d.Credit != "" {
		fmt.Fprintf(&b, "Contributed by %s.\n\n", d.Credit)
	}
	fmt.Fprintf(&b, "Kind: `%s` · Source: `%s` · Tier: `unassigned`\n\nSigned-off-by: %s\n\n## Files\n", d.Kind, d.Source, d.SignOff)
	paths := make([]string, 0, len(d.Files))
	for p := range d.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		lang := strings.TrimPrefix(filepath.Ext(p), ".")
		if lang == "yml" {
			lang = "yaml"
		}
		fmt.Fprintf(&b, "\n### `%s`\n\n````%s\n%s\n````\n", p, lang, strings.TrimRight(d.Files[p], "\n"))
	}
	return b.String()
}

// RefreshProposals follows contributions proposed through GitHub's "propose
// a new file" page: it finds the pull request each became (by the
// contribution id in its description) and records whether it is open,
// merged or closed. A few at a time, newest first; the token may be empty
// for a public rules repository.
func (c *console) RefreshProposals(ctx context.Context, token string, h ghapp.Hosts) {
	cl := ghapp.NewClient(h)
	checked := 0
	for _, r := range loadContribs(c.dataDir) {
		if checked >= 5 {
			return
		}
		if r.Target == "" || !(strings.HasPrefix(r.Status, "pull request started") || r.Status == proposalOpen) {
			continue
		}
		checked++
		var res struct {
			Items []struct {
				Number      int    `json:"number"`
				State       string `json:"state"`
				HTMLURL     string `json:"html_url"`
				PullRequest struct {
					MergedAt *string `json:"merged_at"`
				} `json:"pull_request"`
			} `json:"items"`
		}
		q := url.Values{"q": {"repo:" + r.Target + " is:pr \"" + r.ID + "\""}}
		if err := cl.API(ctx, http.MethodGet, "/search/issues?"+q.Encode(), token, nil, &res); err != nil || len(res.Items) == 0 {
			continue
		}
		it := res.Items[0]
		status := proposalOpen
		switch {
		case it.PullRequest.MergedAt != nil && *it.PullRequest.MergedAt != "":
			status = proposalMerged
		case it.State == "closed":
			status = proposalClosed
		}
		if status == r.Status && r.URL == it.HTMLURL {
			continue
		}
		r.Status, r.URL, r.PR, r.Repo = status, it.HTMLURL, it.Number, r.Target
		_ = saveContrib(c.dataDir, r)
	}
}

// What a proposal on GitHub became.
const (
	proposalOpen   = "pull request open on GitHub"
	proposalMerged = "pull request merged on GitHub"
	proposalClosed = "pull request closed on GitHub without merging"
)

// ContribGitHubRepo is where "Open a pull request on GitHub" proposes to.
func (c *console) ContribGitHubRepo() string { return c.current().ContribGitHubRepo() }

// ruleFolder is a rule's folder name in the rules repository:
// <category>.<name in kebab case>, as rules/v1/pre-merge/<language>/ and
// rules/v1/runtime/ use.
func ruleFolder(category, name string) string {
	if category == "" || name == "" {
		return ""
	}
	return category + "." + slug(name)
}

// contribRuleDir names the rule a contribution is about, in the rules
// repository's folder format.
func (c *console) contribRuleDir(source string) string {
	kind, id, _ := strings.Cut(source, ":")
	switch kind {
	case "rule":
		if ch, _ := c.find(id); ch != nil {
			return ruleFolder(ch.Category, ch.Name)
		}
	case "finding":
		it, err := c.recs.Get(context.Background(), id)
		if err != nil || it == nil {
			return ""
		}
		if it.AISuggested() {
			return ruleFolder(it.Category, firstNonEmpty(it.Title, it.Name))
		}
		checks, _ := c.live.Current()
		for _, ch := range checks {
			if ch.ID == it.CheckID {
				return ruleFolder(ch.Category, ch.Name)
			}
		}
		return ruleFolder(it.Category, it.Name)
	}
	return ""
}

var checkIDLine = regexp.MustCompile(`(?m)^(\s*-?\s*id:\s*)\S+\s*$`)

// inRulesLayout puts a contribution's files where they go in the rules
// repository (rules/v1/pre-merge/<language>/<folder>/... for a check on code,
// rules/v1/runtime/<folder>/... for a runtime signal) and gives a contributed
// rule the folder's name as its id, instead of the local one (01.x.custom,
// 23.proposed-...).
func inRulesLayout(d ui.ContributionDraft, folder string) ui.ContributionDraft {
	out := d
	out.Files = map[string]string{}
	var check string
	for p, content := range d.Files {
		if path.Base(p) == "check.yaml" {
			check = content
			break
		}
	}
	base := rulesBase + "/" + layoutDir(check) + "/" + folder + "/"
	for p, content := range d.Files {
		rel := p
		if strings.HasPrefix(rel, "contributions/") {
			parts := strings.SplitN(rel, "/", 3)
			if len(parts) == 3 {
				rel = parts[2]
			}
		}
		if path.Base(rel) == "check.yaml" {
			content = checkIDLine.ReplaceAllString(content, "${1}"+folder)
		}
		out.Files[base+rel] = content
	}
	return out
}

// contributeAll is Auto Contribute from the command line: the running engine
// gathers and prepares everything not yet sent and returns the GitHub links
// to open, one per part.
func contributeAll(out io.Writer, engine, token, signoff string) error {
	if engine == "" {
		return usageError{"--all asks a running engine: add --engine URL (and --token)"}
	}
	var res struct {
		Plan  *ui.ContribPlan `json:"plan"`
		Parts []ui.AutoPart   `json:"parts"`
		Note  string          `json:"note"`
	}
	if err := newEngineClient(engine, token).post("/api/contributions/auto", url.Values{"signoff": {signoff}}, &res); err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	if pl := res.Plan; pl != nil {
		fmt.Fprintf(out, "Plan: %d to send, %d merged into duplicates, %d left out\n", pl.Send, pl.Merge, pl.Leave)
		for _, it := range pl.Items {
			if it.Decision == "leave" {
				fmt.Fprintf(out, "  left out: %s (%s)\n", it.Title, it.Reason)
			}
		}
	}
	links := false
	for _, p := range res.Parts {
		if p.Pull {
			fmt.Fprintf(out, "%s: %d item(s), %d rule(s) passing\n  pull request: %s\n", p.Title, p.Items, p.Passing, p.URL)
			continue
		}
		links = true
		fmt.Fprintf(out, "%s: %d item(s), %d rule(s) passing\n  open: %s\n", p.Title, p.Items, p.Passing, p.URL)
		for _, sk := range p.Skipped {
			fmt.Fprintf(out, "  left out (too big for a GitHub link): %s\n", sk)
		}
	}
	if res.Note != "" {
		fmt.Fprintln(out, res.Note)
	}
	if links {
		fmt.Fprintln(out, "On GitHub press Propose changes, then Create pull request.")
	}
	return nil
}

var (
	kindLine     = regexp.MustCompile(`(?m)^\s*-?\s*kind:\s*"?([a-z-]+)`)
	languageList = regexp.MustCompile(`languages:\s*\[\s*"?([a-z]+)`)
	languageItem = regexp.MustCompile(`(?m)languages:\s*\n\s*-\s*"?([a-z]+)`)
)

// layoutDir is where a rule's folder sits under rules/v1, from its check.yaml:
// "runtime" for a runtime signal, otherwise "pre-merge/<language>" from its
// first language (TypeScript with JavaScript; Python when none is given).
func layoutDir(checkYAML string) string {
	if m := kindLine.FindStringSubmatch(checkYAML); m != nil && m[1] == "runtime" {
		return "runtime"
	}
	lang := "python"
	if m := languageList.FindStringSubmatch(checkYAML); m != nil {
		lang = m[1]
	} else if m := languageItem.FindStringSubmatch(checkYAML); m != nil {
		lang = m[1]
	}
	if lang == "typescript" {
		lang = "javascript"
	}
	return "pre-merge/" + lang
}
