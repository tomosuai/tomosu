// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// `publish`: posts a scan's results to a code host from CI.
// One comment on the pull or merge request, updated in place on every run;
// on Bitbucket also a Code Insights report with one annotation per finding.
// GitLab's native report is the Code Quality artifact (`scan --format
// gitlab`), and GitHub's is SARIF (the GitHub Action uploads it). A public
// repository never gets runtime evidence.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/tomosuai/tomosu/engine/codehost"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/report"
)

// hostTarget is a code host with where to post.
type hostTarget struct {
	host   codehost.Host
	repo   string
	pr     int
	commit string
}

var pullRef = regexp.MustCompile(`^refs/pull/(\d+)/`)

// resolveHost builds a client from flags, the config and the CI's own
// variables, in that order.
func resolveHost(name, repo, api, token string, pr int, cfg *config.Config) (*hostTarget, error) {
	var hs config.HostSettings
	if cfg != nil {
		switch name {
		case "github":
			hs = cfg.Integrations.GitHub
		case "gitlab":
			hs = cfg.Integrations.GitLab
		case "bitbucket":
			hs = cfg.Integrations.Bitbucket
		}
	}
	t := &hostTarget{pr: pr}
	switch name {
	case "github":
		repo = firstNonEmpty(repo, hs.Repo, os.Getenv("GITHUB_REPOSITORY"))
		api = firstNonEmpty(api, hs.API, os.Getenv("GITHUB_API_URL"))
		token = firstNonEmpty(token, hs.Token, os.Getenv("GITHUB_TOKEN"))
		if t.pr == 0 {
			if m := pullRef.FindStringSubmatch(os.Getenv("GITHUB_REF")); m != nil {
				t.pr, _ = strconv.Atoi(m[1])
			}
		}
		t.commit = os.Getenv("GITHUB_SHA")
		if repo == "" || token == "" {
			return nil, fmt.Errorf("GitHub needs a repository (--repo owner/name or GITHUB_REPOSITORY) and a token (GITHUB_TOKEN or %s)", config.KeyEnv("integrations.github.token"))
		}
		t.host = codehost.NewGitHub(api, repo, token)
	case "gitlab":
		repo = firstNonEmpty(repo, hs.Repo, os.Getenv("CI_PROJECT_ID"))
		api = firstNonEmpty(api, hs.API, os.Getenv("CI_API_V4_URL"))
		token = firstNonEmpty(token, hs.Token, os.Getenv("GITLAB_TOKEN"))
		if t.pr == 0 {
			t.pr, _ = strconv.Atoi(os.Getenv("CI_MERGE_REQUEST_IID"))
		}
		t.commit = os.Getenv("CI_COMMIT_SHA")
		if repo == "" || token == "" {
			return nil, fmt.Errorf("GitLab needs a project (--repo group/name or CI_PROJECT_ID) and a project access token with api scope (GITLAB_TOKEN or %s)", config.KeyEnv("integrations.gitlab.token"))
		}
		t.host = codehost.NewGitLab(api, repo, token)
	case "bitbucket":
		if repo == "" {
			repo = hs.Repo
		}
		if repo == "" && os.Getenv("BITBUCKET_WORKSPACE") != "" {
			repo = os.Getenv("BITBUCKET_WORKSPACE") + "/" + os.Getenv("BITBUCKET_REPO_SLUG")
		}
		token = firstNonEmpty(token, hs.Token, os.Getenv("BITBUCKET_TOKEN"))
		if t.pr == 0 {
			t.pr, _ = strconv.Atoi(os.Getenv("BITBUCKET_PR_ID"))
		}
		t.commit = os.Getenv("BITBUCKET_COMMIT")
		ws, rp, ok := cutRepo(repo)
		if !ok || token == "" {
			return nil, fmt.Errorf("Bitbucket needs a repository (--repo workspace/name or BITBUCKET_WORKSPACE and BITBUCKET_REPO_SLUG) and a repository access token (BITBUCKET_TOKEN or %s)", config.KeyEnv("integrations.bitbucket.token"))
		}
		t.host = codehost.NewBitbucket(firstNonEmpty(api, hs.API), ws, rp, token)
	default:
		return nil, fmt.Errorf("unknown code host %q; use github, gitlab or bitbucket", name)
	}
	t.repo = repo
	return t, nil
}

func cutRepo(r string) (string, string, bool) {
	for i := 0; i < len(r); i++ {
		if r[i] == '/' {
			return r[:i], r[i+1:], i > 0 && i < len(r)-1
		}
	}
	return "", "", false
}

func runPublish(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	to := fs.String("to", "", "github, gitlab or bitbucket")
	file := fs.String("report", "", "the JSON report written by 'scan --format json'")
	repo := fs.String("repo", "", "repository (default: from the config or the CI's variables)")
	api := fs.String("api", "", "API URL for a self-hosted instance")
	pr := fs.Int("pr", 0, "pull or merge request number (default: from the CI's variables)")
	commit := fs.String("commit", "", "commit for Bitbucket Code Insights (default: BITBUCKET_COMMIT)")
	name := fs.String("name", brand.DisplayName, "heading of the comment")
	dry := fs.Bool("dry-run", false, "print what would be posted and post nothing")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if *to == "" || *file == "" {
		return usageError{"usage: publish --to github|gitlab|bitbucket --report results.json [--pr N] [--repo R] [--dry-run]"}
	}
	b, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	var rep report.Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return fmt.Errorf("%s is not a JSON report from `scan --format json`: %v", *file, err)
	}
	cfg, _ := loadConfig(*cf, false, errw)
	if *dry {
		fmt.Fprint(out, report.Markdown(&rep, *name, true))
		return nil
	}
	t, err := resolveHost(*to, *repo, *api, "", *pr, cfg)
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	if *commit != "" {
		t.commit = *commit
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	public, desc, err := t.host.Check(ctx)
	if err != nil {
		return codeError{code: exitScanError, msg: "connecting to " + *to + ": " + err.Error()}
	}
	fmt.Fprintf(out, "connected to %s\n", desc)
	if public {
		fmt.Fprintln(out, "the repository is public: no runtime evidence is included")
	}
	posted := ""
	if t.pr > 0 {
		where, err := t.host.UpsertComment(ctx, t.pr, report.Markdown(&rep, *name, public))
		if err != nil {
			return codeError{code: exitScanError, msg: "posting the comment: " + err.Error()}
		}
		posted = where
		fmt.Fprintf(out, "comment on #%d updated: %s\n", t.pr, where)
	} else {
		fmt.Fprintln(out, "no pull or merge request number (--pr), so no comment was posted")
	}
	if bb, ok := t.host.(*codehost.Bitbucket); ok && t.commit != "" {
		result, details, anns := report.BitbucketInsights(&rep)
		r := codehost.Report{ID: brand.ProductName + "-reliability", Title: brand.DisplayName + " reliability", Details: details,
			ReportType: "BUG", Reporter: brand.DisplayName, Result: result,
			Data: []codehost.ReportData{{Title: "Findings", Type: "NUMBER", Value: len(rep.Findings)}}}
		for _, a := range anns {
			r.Annotations = append(r.Annotations, codehost.Annotation{ExternalID: a.ExternalID, AnnotationType: "BUG", Summary: a.Summary, Details: a.Details, Path: a.Path, Line: a.Line, Severity: a.Severity})
		}
		if err := bb.PublishReport(ctx, t.commit, r); err != nil {
			return codeError{code: exitScanError, msg: "publishing the Code Insights report: " + err.Error()}
		}
		fmt.Fprintf(out, "Code Insights report published on %s with %d annotation(s)\n", t.commit, len(anns))
	}
	logEvents(ef.dir(), cfg, events.Event{Kind: events.KindPublish, Source: "cli", Label: *to, Repo: t.repo, Count: len(rep.Findings), Detail: posted})
	return nil
}
