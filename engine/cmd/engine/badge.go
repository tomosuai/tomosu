// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// The public PRI badge: `scan --publish-badge` and `badge remove`
// (docs/badge.md). Publishing is its own choice, asked for once per
// repository, separate from everything else sent to Tomosu cloud.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/badge"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/pri"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/state"
)

// badgeScan is what a finished scan hands to the badge.
type badgeScan struct {
	root     string
	findings []finding.Finding // rule findings, before any local rejection
	src      *ruleSource
	ev       *rules.Evaluator
	idx      *indexer.Index
	files    int
	yes      bool
}

// getenv and badgeHTTP are replaced in tests.
var (
	getenv    = os.Getenv
	badgeHTTP = &http.Client{Timeout: 20 * time.Second}
)

// badgeScope is what decides whether a scan covers the whole checkout as
// it is, with the rules everyone uses.
type badgeScope struct {
	diff, index, ghRepo   string
	shadow, thirdPartyOut bool
	excludes              []string
}

// conflict names what makes the scan something other than a full scan of
// the checkout, "" when nothing does. Settings from config.yaml count too
// (they are applied to the flags first).
func (b badgeScope) conflict() string {
	switch {
	case b.diff != "":
		return "--diff"
	case b.index != "":
		return "--index"
	case b.ghRepo != "":
		return "--github"
	case b.shadow:
		return "--report-shadow"
	case b.thirdPartyOut:
		return "--exclude-third-party"
	case len(b.excludes) > 0:
		return "--exclude (or exclude: in config.yaml)"
	}
	return ""
}

// badgeLocalRulesOK lets tests publish with rules from a folder; a real
// badge needs the signed rules everyone has.
var badgeLocalRulesOK = false

// badgeRulesProblem says why these rules cannot back a public score, "" when
// they can: only a signed bundle (installed or embedded) is the same for
// everyone.
func badgeRulesProblem(src *ruleSource) string {
	if badgeLocalRulesOK || src.from == "installed bundle" || src.from == "embedded snapshot" {
		return ""
	}
	return "a badge is scored with the signed rules everyone uses; leave out --rules and " + brand.Env("RULES_DIR")
}

// badgeRules keeps the rules everyone has: a Pro rule a licence adds is left
// out, with its findings, so one repository scores the same for anyone.
func badgeRules(checks []*rules.Check, fs []finding.Finding) ([]*rules.Check, []finding.Finding) {
	pro := map[string]bool{}
	var keep []*rules.Check
	for _, ch := range checks {
		if ch.Tier == rules.TierPro {
			pro[ch.ID] = true
			continue
		}
		keep = append(keep, ch)
	}
	var kept []finding.Finding
	for _, f := range fs {
		if !pro[f.CheckID] {
			kept = append(kept, f)
		}
	}
	return keep, kept
}

// measureForBadge collects the repository's PRI facts from the scan.
func measureForBadge(ctx context.Context, bs badgeScan, repo string) pri.Measurement {
	checks, findings := badgeRules(bs.src.checks, bs.findings)
	var preMerge, signals []*rules.Check
	for _, ch := range checks {
		switch {
		case ch.Kind == rules.KindPreMerge && ch.Scored():
			preMerge = append(preMerge, ch)
		case ch.Kind == rules.KindRuntime && ch.Scored():
			signals = append(signals, ch)
		}
	}
	var applies func(*rules.Check) bool
	if set := premerge.Applicability(ctx, bs.ev, preMerge, bs.idx, premerge.Options{}); set != nil {
		applies = func(ch *rules.Check) bool { return set[ch.ID] }
	}
	catName := func(id string) string {
		if c := bs.src.category(id); c != nil {
			return c.Name
		}
		return ""
	}
	return pri.Collect(pri.Input{Kind: pri.KindRepo, Name: repo, Scanned: true, Findings: findings, Checks: preMerge, Signals: signals,
		Applicable: applies, CategoryName: catName, Files: bs.files})
}

// badgeCloud returns a client for the badge calls, or why there is none.
func badgeCloud(cfg *config.Config, dataDir string) (*cloudclient.Client, string, error) {
	link := newCloudLink(cfg, dataDir, nil)
	if !link.Open() {
		return nil, "", errors.New("this build has no " + brand.DisplayName + " cloud address, so it cannot publish a badge (release downloads and `make build` have one)")
	}
	c, err := link.BadgeClient()
	if err != nil {
		return nil, "", err
	}
	return c, link.CloudURL(), nil
}

// publishBadge runs after a successful scan with --publish-badge. From GitHub
// Actions it refreshes an already published badge and only warns when it
// cannot: the scan's own result stands. From a terminal it asks, signs in
// with GitHub and publishes; a failure there is the command's error.
func publishBadge(ctx context.Context, cfg *config.Config, dataDir string, bs badgeScan, errw io.Writer) error {
	run, inActions := badge.FromActions(getenv)
	if inActions {
		if err := refreshBadgeFromActions(ctx, cfg, dataDir, bs, run, errw); err != nil {
			fmt.Fprintf(errw, "warning: the PRI badge was not refreshed: %v\n", err)
		}
		return nil
	}
	if err := publishBadgeFromTerminal(ctx, cfg, dataDir, bs, errw); err != nil {
		return codeError{code: exitScanError, msg: "the PRI badge was not published: " + err.Error()}
	}
	return nil
}

func refreshBadgeFromActions(ctx context.Context, cfg *config.Config, dataDir string, bs badgeScan, run badge.ActionsRun, errw io.Writer) error {
	co, err := badge.Inspect(bs.root, run.Repo)
	if err != nil {
		return err
	}
	if run.Commit != co.Commit {
		return fmt.Errorf("the checkout (%s) is not the commit this workflow runs for (%s)", shortSHA(co.Commit), shortSHA(run.Commit))
	}
	if run.Branch == "" {
		return errors.New("this run is not for a branch; a badge is refreshed only from its repository's default branch")
	}
	switch run.Event {
	case "push", "schedule", "workflow_dispatch":
	default:
		return errors.New(badge.Reason("wrong_event"))
	}
	if !run.CanSign() {
		return errors.New("add `permissions: id-token: write` to the job so GitHub can vouch for this run (by default GitHub does not give it to pull requests from forks)")
	}
	c, audience, err := badgeCloud(cfg, dataDir)
	if err != nil {
		return err
	}
	co.Branch = run.Branch
	p, err := badge.Build(measureForBadge(ctx, bs, co.Repo), co, brand.Version, bs.src.version, time.Now())
	if err != nil {
		return err
	}
	tok, err := run.Token(ctx, badgeHTTP, audience)
	if err != nil {
		return err
	}
	res, err := c.BadgePublish(ctx, tok, p)
	if err != nil {
		return explainBadgeError(err)
	}
	fmt.Fprintf(errw, "PRI badge refreshed: %s scores %d (%s), %s\n", res.Repository, res.PRI, res.Band, res.ReportURL)
	if res.Markdown != "" {
		fmt.Fprintf(errw, "README line: %s\n", res.Markdown)
	}
	return nil
}

func publishBadgeFromTerminal(ctx context.Context, cfg *config.Config, dataDir string, bs badgeScan, errw io.Writer) error {
	co, err := badge.Inspect(bs.root, "")
	if err != nil {
		return err
	}
	c, _, err := badgeCloud(cfg, dataDir)
	if err != nil {
		return err
	}
	m := measureForBadge(ctx, bs, co.Repo)
	// The branch is the repository's default branch, which the sign-in
	// confirms; the summary shows the checked-out one meanwhile.
	co.Branch = firstNonEmpty(co.Branch, "(default branch)")
	preview, err := badge.Build(m, co, brand.Version, bs.src.version, time.Now())
	if err != nil {
		return err
	}
	if !bs.yes && !badgeConsented(dataDir, co.Repo) {
		in, ok := confirmReader()
		if !ok {
			return errors.New("publishing is asked for once per repository: run this in a terminal, or pass --badge-yes after reading docs/badge.md")
		}
		fmt.Fprintf(errw, "\nPublish %s's PRI as a public badge? This sends, after a GitHub sign-in that checks you maintain it:\n%s", co.Repo, badge.Summary(preview))
		fmt.Fprintf(errw, "The score and a summary by category become public at the badge and report addresses. Publish? [y/N] ")
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return errors.New("not published; nothing was sent")
		}
	}
	sctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	pass, err := badge.SignIn(sctx, c, badge.Publish, co.Repo, co.Commit, browserOpener, errw)
	if err != nil {
		return explainBadgeError(err)
	}
	if pass.Commit != co.Commit || !strings.EqualFold(pass.Repository, co.Repo) {
		return errors.New("the sign-in came back for another repository or commit")
	}
	p := preview
	p.Repository, p.Branch = pass.Repository, pass.DefaultBranch
	res, err := c.BadgePublish(ctx, pass.Pass, p)
	if err != nil {
		return explainBadgeError(err)
	}
	rememberBadgeConsent(dataDir, co.Repo)
	fmt.Fprintf(errw, "\nPRI badge published: %s scores %d (%s, %s).\nPaste this line into your README:\n\n  %s\n\nReport: %s\n", res.Repository, res.PRI, res.Band, res.Label, res.Markdown, res.ReportURL)
	fmt.Fprintf(errw, "To keep it fresh, run `%s scan . --publish-badge` in GitHub Actions on pushes to %s (needs `permissions: id-token: write`). To take it down: `%s badge remove`.\n",
		brand.BinaryName, pass.DefaultBranch, brand.BinaryName)
	return nil
}

// explainBadgeError turns the cloud's refusal codes into words.
func explainBadgeError(err error) error {
	var ce *cloudclient.Error
	if errors.As(err, &ce) && ce.Detail != "" {
		code, _, _ := strings.Cut(ce.Detail, ":")
		if r := badge.Reason(code); r != code {
			return errors.New(r)
		}
	}
	return err
}

// ── Consent, remembered per repository in the state database ───────────────

func badgeConsentKey(repo string) string { return "badge/consent/" + strings.ToLower(repo) }

func badgeConsented(dataDir, repo string) bool {
	db, err := state.Open(dataDir)
	if err != nil {
		return false
	}
	_, ok, err := db.GetDoc(badgeConsentKey(repo))
	return err == nil && ok
}

func rememberBadgeConsent(dataDir, repo string) {
	db, err := state.Open(dataDir)
	if err != nil {
		return
	}
	b, _ := json.Marshal(map[string]string{"at": time.Now().UTC().Format(time.RFC3339)})
	_ = db.PutDoc(badgeConsentKey(repo), b)
}

// ── badge remove ─────────────────────────────────────────────────────────────

func runBadge(args []string, out, errw io.Writer) error {
	if len(args) == 0 || args[0] != "remove" {
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
			fmt.Fprintln(out, badgeUsage())
			return flag.ErrHelp
		}
		return usageError{badgeUsage()}
	}
	fs := flag.NewFlagSet("badge remove", flag.ContinueOnError)
	fs.SetOutput(out)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	repo := fs.String("repo", "", "the GitHub repository (owner/name); default: the checkout's origin remote")
	pos, err := parseAnywhere(fs, args[1:])
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usageError{badgeUsage()}
	}
	root := "."
	if len(pos) == 1 {
		root = pos[0]
	}
	name, err := badge.ResolveRepo(root, *repo)
	if err != nil {
		return usageError{err.Error()}
	}
	cfg, err := loadConfig(*cf, false, errw)
	if err != nil {
		return err
	}
	c, _, err := badgeCloud(cfg, ef.dir())
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pass, err := badge.SignIn(ctx, c, badge.Unpublish, name, "", browserOpener, errw)
	if err != nil {
		return codeError{code: exitScanError, msg: explainBadgeError(err).Error()}
	}
	if err := c.BadgeUnpublish(ctx, pass.Pass, pass.Repository); err != nil {
		return codeError{code: exitScanError, msg: explainBadgeError(err).Error()}
	}
	fmt.Fprintf(out, "The PRI badge of %s is removed: it shows \"not scanned\" and its report is gone. Remove the line from your README too.\n", pass.Repository)
	return nil
}

func badgeUsage() string {
	return fmt.Sprintf(`usage:
  %[1]s scan [path] --publish-badge [--badge-yes]   publish (or, in GitHub Actions, refresh) the repository's PRI badge
  %[1]s badge remove [path] [--repo owner/name]   take the badge and its report down (GitHub sign-in)
See docs/badge.md.`, brand.BinaryName)
}
