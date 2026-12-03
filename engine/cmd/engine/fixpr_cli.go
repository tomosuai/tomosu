// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
)

// acceptAsPR is `fix accept --pr`: the same pull request the console opens,
// from the terminal, with this machine's GitHub sign-in.
func acceptAsPR(out, errw io.Writer, ef engineFlags, client *engineClient, remote *engineItem, reaction graph.Reaction, root, repo, rulesFlag string, dryRun bool) error {
	st := ghapp.OpenStore(ef.dir())
	a := st.App()
	if a == nil {
		return codeError{code: exitScanError, msg: fmt.Sprintf("GitHub is not connected here: run `%s connect github` (or use the same --data-dir as the engine), then `%s login github`", brand.BinaryName, brand.BinaryName)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tok, user, err := st.UserToken(ctx)
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	var f *finding.Finding
	var checks []*rules.Check
	version := ""
	if remote != nil {
		f = &remote.Finding
		src, err := loadRules(rulesFlag, ef, errw)
		if err != nil {
			return err
		}
		checks, version = src.checks, src.version
	} else {
		ls, err := scanLocal(root, repo, rulesFlag, ef, errw, true)
		if err != nil {
			return err
		}
		if f = ls.find(reaction.FindingID); f == nil {
			return notFound(reaction.FindingID, root)
		}
		checks, version = ls.src.checks, ls.src.version
	}
	var check *rules.Check
	for _, c := range checks {
		if c.ID == f.CheckID {
			check = c
		}
	}
	reaction.CheckID = f.CheckID
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return err
	}
	req := fixpr.Request{Finding: *f, Check: check, Eval: ev, RulesVersion: version, Hosts: a.Hosts(), Token: tok, Login: user.Login, FixSource: "template"}
	if dryRun {
		fmt.Fprintf(out, "would open a pull request on %s as %s for %s (dry run: nothing sent)\n", f.Location.Repo, user.Login, f.ID)
		return nil
	}
	rec, err := fixpr.Open(ctx, req)
	if err != nil {
		if errors.Is(err, fixpr.ErrGone) || errors.Is(err, fixpr.ErrNoDropIn) || errors.Is(err, fixpr.ErrNoCode) {
			return codeError{code: exitScanError, msg: "no pull request was opened: " + err.Error()}
		}
		return err
	}
	verb := "opened"
	if rec.Existing {
		verb = "already open"
	}
	fmt.Fprintf(out, "pull request %s: %s\n%s\n", verb, rec.URL, rec.Note)
	if client == nil {
		_, _ = fixpr.OpenStore(ef.dir()).Put(*rec)
	}
	reaction.Note = firstNonEmpty(reaction.Note, "pull request "+rec.URL)
	auto := "0"
	if rec.AutoMerge {
		auto = "1"
	}
	return recordWith(out, ef, client, reaction, "accepted", url.Values{"pr_url": {rec.URL}, "pr_number": {strconv.Itoa(rec.Number)},
		"pr_repo": {rec.Repo}, "pr_branch": {rec.Branch}, "pr_auto_merge": {auto}, "pr_by": {rec.OpenedBy}, "pr_fix_source": {rec.FixSource}})
}

// fix prs: the fix pull requests, from the engine or this machine.
func runFixPRs(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("fix prs", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	engine := fs.String("engine", "", "running engine to ask (e.g. http://localhost:7600)")
	token := fs.String("token", "", "the engine's UI token, for --refresh (env "+brand.Env("UI_TOKEN")+")")
	refresh := fs.Bool("refresh", false, "check their status on GitHub first")
	asJSON := fs.Bool("json", false, "print as JSON")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	var rs []fixpr.Record
	if *engine != "" {
		c := newEngineClient(*engine, *token)
		var resp struct {
			PullRequests []fixpr.Record `json:"pull_requests"`
		}
		var err error
		if *refresh {
			err = c.post("/api/fix-prs/refresh", url.Values{}, &resp)
		} else {
			err = c.get("/api/fix-prs", &resp)
		}
		if err != nil {
			return err
		}
		rs = resp.PullRequests
	} else {
		st := fixpr.OpenStore(ef.dir())
		if *refresh {
			gh := ghapp.OpenStore(ef.dir())
			a := gh.App()
			if a == nil {
				return codeError{code: exitScanError, msg: "GitHub is not connected here"}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			tok, _, err := gh.UserToken(ctx)
			if err != nil {
				return codeError{code: exitScanError, msg: err.Error()}
			}
			changed, err := st.Refresh(ctx, a.Hosts(), func(context.Context, string) (string, error) { return tok, nil })
			if err != nil {
				fmt.Fprintf(errw, "warning: %v\n", err)
			}
			// A merged fix's code is in the repository now: drop the copy
			// the agent memory kept.
			if ids := mergedFindings(changed); len(ids) > 0 {
				_, _ = agentmem.Open(ef.dir(), 0).TrimCode(ids)
			}
		}
		var err error
		if rs, err = st.List(); err != nil {
			return err
		}
	}
	if *asJSON {
		if rs == nil {
			rs = []fixpr.Record{}
		}
		return writeJSONOut(out, map[string]any{"pull_requests": rs, "stats": fixpr.Summarise(rs, time.Time{})})
	}
	if len(rs) == 0 {
		fmt.Fprintln(out, "No fix pull requests yet.")
		return nil
	}
	s := fixpr.Summarise(rs, time.Time{})
	fmt.Fprintf(out, "%d opened · %d merged · %d open · %d closed", s.Opened, s.Merged, s.Open, s.Closed)
	if s.MedianHoursToMerge > 0 {
		fmt.Fprintf(out, " · median %.1f h to merge", s.MedianHoursToMerge)
	}
	fmt.Fprintln(out)
	for _, r := range rs {
		auto := ""
		if r.State == fixpr.StateOpen && r.AutoMerge {
			auto = " (auto-merge)"
		}
		fmt.Fprintf(out, "%-7s %s#%d%s  %s  %s  %s\n", r.State, r.Repo, r.Number, auto, r.CheckID, r.OpenedBy, r.URL)
	}
	return nil
}

// downloadBranch fetches a GitHub branch into a temporary folder with this
// machine's GitHub sign-in. cleanup deletes it.
func downloadBranch(ef engineFlags, repo, branch string, public bool, errw io.Writer) (string, func(), error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var hosts ghapp.Hosts
	tok := ""
	if public {
		// A public repository is read anonymously: no app, no sign-in.
		hosts = ghapp.DefaultHosts
		if a := ghapp.OpenStore(ef.dir()).App(); a != nil {
			hosts = a.Hosts()
		}
		r, err := ghscan.ParseRepo(repo)
		if err != nil {
			return "", nil, usageError{err.Error()}
		}
		info, err := ghscan.RepoInfo(ctx, hosts, "", r)
		if err != nil || info.Private {
			return "", nil, codeError{code: exitScanError, msg: fmt.Sprintf("%s is not a public repository GitHub can show without sign-in", r)}
		}
		repo = info.FullName
	} else {
		st := ghapp.OpenStore(ef.dir())
		a := st.App()
		if a == nil {
			return "", nil, codeError{code: exitScanError, msg: fmt.Sprintf("GitHub is not connected here: run `%s connect github`, then `%s login github` (or add --public for a public repository)", brand.BinaryName, brand.BinaryName)}
		}
		var err error
		tok, _, err = st.UserToken(ctx)
		if err != nil {
			return "", nil, codeError{code: exitScanError, msg: err.Error()}
		}
		hosts = a.Hosts()
	}
	repo = ghapp.NormalizeRepo(repo, hosts.Web)
	if repo == "" {
		return "", nil, usageError{"--github wants owner/name"}
	}
	if branch == "" {
		_, def, err := ghscan.Branches(ctx, hosts, tok, repo)
		if err != nil {
			return "", nil, codeError{code: exitScanError, msg: err.Error()}
		}
		branch = def
	}
	dir, err := os.MkdirTemp("", "branch-scan-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	sha, err := ghscan.Head(ctx, hosts, tok, repo, branch)
	if err != nil {
		cleanup()
		return "", nil, codeError{code: exitScanError, msg: err.Error()}
	}
	if err := ghscan.Download(ctx, hosts, tok, repo, sha, dir); err != nil {
		cleanup()
		return "", nil, codeError{code: exitScanError, msg: fmt.Sprintf("downloading %s at %s: %v", repo, branch, err)}
	}
	fmt.Fprintf(errw, "scanning %s at %s (downloaded to a temporary folder, deleted afterwards)\n", repo, branch)
	return dir, cleanup, nil
}
