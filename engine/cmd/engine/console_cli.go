// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Every console action from the terminal. Each command calls the same
// engine API the console's buttons call, on a running engine (--engine, or
// TOMOSU_ENGINE). With `login github|gitlab|bitbucket --engine URL` done
// first, they act as the signed-in person, exactly like the console: pull
// and merge requests are opened as them, branch scans read what they can
// read. With an access key (--token) they act as that key.
//
// TestEveryConsoleActionHasACommand fails when a console action has no
// command here or elsewhere.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

type consoleCmd struct {
	fs     *flag.FlagSet
	engine *string
	token  *string
	asJSON *bool
}

func newConsoleCmd(name string) *consoleCmd {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	return &consoleCmd{fs: fs,
		engine: fs.String("engine", defaultEngine(), "running engine (env "+brand.Env("ENGINE")+")"),
		token:  fs.String("token", "", "an access key or the start-up key (default: this terminal's sign-in with the engine, then "+brand.Env("UI_TOKEN")+")"),
		asJSON: fs.Bool("json", false, "print the engine's answer as JSON")}
}

func (c *consoleCmd) parse(args []string) ([]string, error) { return parseAnywhere(c.fs, args) }

// client talks to the engine; slow is for actions that can take minutes
// (Auto Fix, Accept all, opening pull requests).
func (c *consoleCmd) client(slow bool) *engineClient {
	cl := newEngineClient(*c.engine, *c.token)
	if slow {
		cl.http.Timeout = 15 * time.Minute
	}
	return cl
}

func engineErr(err error) error { return codeError{code: exitScanError, msg: err.Error()} }

// answer prints an action's result: the engine's message and the useful
// fields around it, or the whole answer as JSON.
func (c *consoleCmd) answer(out io.Writer, resp map[string]any, fallback string) error {
	if *c.asJSON {
		return writeJSONOut(out, resp)
	}
	printed := false
	for _, k := range []string{"message", "note"} {
		if s, ok := resp[k].(string); ok && s != "" {
			fmt.Fprintln(out, s)
			printed = true
		}
	}
	for _, k := range []string{"accepted", "rejected", "skipped"} {
		if v, ok := resp[k]; ok {
			fmt.Fprintf(out, "%s: %v\n", k, v)
			printed = true
		}
	}
	if pr, ok := resp["pull_request"]; ok && pr != nil {
		switch p := pr.(type) {
		case string:
			if p != "" {
				fmt.Fprintf(out, "pull request: %s\n", p)
			}
		case map[string]any:
			if u, _ := p["url"].(string); u != "" {
				fmt.Fprintf(out, "pull request: %s\n", u)
			}
		}
		printed = true
	}
	if ps, ok := resp["problems"].([]any); ok {
		for _, p := range ps {
			fmt.Fprintf(out, "problem: %v\n", p)
		}
	}
	if !printed {
		fmt.Fprintln(out, fallback)
	}
	return nil
}

func (c *consoleCmd) post(out io.Writer, path string, form url.Values, slow bool, fallback string) error {
	var resp map[string]any
	if err := c.client(slow).post(path, form, &resp); err != nil {
		return engineErr(err)
	}
	return c.answer(out, resp, fallback)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// --- findings ---

// runFindings lists the engine's findings (the Findings page).
func runFindings(args []string, out, errw io.Writer) error {
	c := newConsoleCmd("findings")
	view := c.fs.String("view", "open", "open, seen (Pre-merge + Runtime), runtime, pre-merge, accepted, rejected or resolved")
	repo := c.fs.String("repo", "", "only this repository (owner/name)")
	origin := c.fs.String("origin", "", "only this origin: pre-merge, runtime or pre-merge+runtime")
	sev := c.fs.String("severity", "", "only this severity: Critical, High or Low")
	if _, err := c.parse(args); err != nil {
		return err
	}
	var resp struct {
		Findings []book.Item `json:"findings"`
	}
	if err := c.client(false).get("/api/findings?view="+url.QueryEscape(*view), &resp); err != nil {
		return engineErr(err)
	}
	keep := []book.Item{}
	for _, it := range resp.Findings {
		if (*repo != "" && !strings.EqualFold(it.Location.Repo, *repo)) ||
			(*origin != "" && !strings.EqualFold(fmt.Sprint(it.Origin), *origin)) ||
			(*sev != "" && !strings.EqualFold(fmt.Sprint(it.Severity), *sev)) {
			continue
		}
		keep = append(keep, it)
	}
	if *c.asJSON {
		return writeJSONOut(out, map[string]any{"findings": keep})
	}
	for _, it := range keep {
		loc := strings.TrimSpace(it.Location.Repo + " " + it.Location.File)
		if it.Location.StartLine > 0 {
			loc += fmt.Sprintf(":%d", it.Location.StartLine)
		}
		state := ""
		if it.Reaction != nil {
			state = "  [" + it.Reaction.Reaction + "]"
		}
		fmt.Fprintf(out, "%-8v %-18v %s  %s  %s%s\n", it.Severity, it.Origin, it.ID, firstNonEmpty(it.Name, it.CheckID), loc, state)
	}
	fmt.Fprintf(out, "%d finding(s)\n", len(keep))
	return nil
}

// --- fix: the Findings page's actions ---

func runFixBulk(action string, args []string, out io.Writer) error {
	c := newConsoleCmd("fix " + action)
	repo := c.fs.String("repo", "", "the repository (owner/name): Accept all and Reject all work on one repository at a time")
	if _, err := c.parse(args); err != nil {
		return err
	}
	if *repo == "" {
		return usageError{"usage: fix " + action + " --repo owner/name"}
	}
	path := "/api/findings/accept-all"
	if action == "reject-all" {
		path = "/api/findings/reject-all"
	}
	return c.post(out, path, url.Values{"repo": {*repo}}, true, "done")
}

// runFixBatchPR opens one pull or merge request with every accepted fix of
// a repository that is not in one yet.
func runFixBatchPR(args []string, out io.Writer) error {
	c := newConsoleCmd("fix pr")
	repo := c.fs.String("repo", "", "the repository (owner/name)")
	if _, err := c.parse(args); err != nil {
		return err
	}
	if *repo == "" {
		return usageError{"usage: fix pr --repo owner/name"}
	}
	return c.post(out, "/api/findings/pr", url.Values{"repo": {*repo}}, true, "done")
}

func runFixRevert(args []string, out io.Writer) error {
	c := newConsoleCmd("fix revert")
	pos, err := c.parse(args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"usage: fix revert <finding-id>   (opens a pull request that takes the fix out again)"}
	}
	return c.post(out, "/api/findings/"+url.PathEscape(pos[0])+"/revert", url.Values{}, true, "revert pull request opened")
}

// runFixGate answers the CI/CD check that held a pull request back: apply
// the corrected changes, or choose per finding.
func runFixGate(args []string, out io.Writer) error {
	usage := usageError{"usage: fix gate apply <gate-id> | fix gate use <finding-id> corrected|original"}
	if len(args) == 0 {
		return usage
	}
	c := newConsoleCmd("fix gate " + args[0])
	pos, err := c.parse(args[1:])
	if err != nil {
		return err
	}
	switch {
	case args[0] == "apply" && len(pos) == 1:
		return c.post(out, "/api/findings/gate/"+url.PathEscape(pos[0])+"/apply", url.Values{}, true, "done")
	case args[0] == "use" && len(pos) == 2 && (pos[1] == "corrected" || pos[1] == "original"):
		return c.post(out, "/api/findings/"+url.PathEscape(pos[0])+"/gate-fix", url.Values{"use": {pos[1]}}, false, "done")
	}
	return usage
}

// --- Auto Fix ---

func runAutofix(args []string, out, errw io.Writer) error {
	usage := usageError{"usage: autofix plan --repo owner/name|--service NAME [--apply] | autofix show <plan-id> | autofix apply <plan-id> [--only IDS] [--skip IDS]"}
	if len(args) == 0 {
		return usage
	}
	c := newConsoleCmd("autofix " + args[0])
	repo := c.fs.String("repo", "", "plan for this repository (the Findings page's Auto Fix)")
	service := c.fs.String("service", "", "plan for this service's What to fix (the Runtime page's Auto Fix)")
	apply := c.fs.Bool("apply", false, "apply the plan right away, as the console's Apply plan with its default ticks")
	only := c.fs.String("only", "", "apply: only these finding ids (comma-separated)")
	skip := c.fs.String("skip", "", "apply: leave these finding ids out (comma-separated)")
	pos, err := c.parse(args[1:])
	if err != nil {
		return err
	}
	type plan struct {
		Plan      string           `json:"plan"`
		Repo      string           `json:"repo"`
		Service   string           `json:"service"`
		Summary   any              `json:"summary"`
		Decisions []map[string]any `json:"decisions"`
		AgentNote string           `json:"agent_note"`
	}
	show := func(p plan) {
		fmt.Fprintf(out, "Auto Fix plan %s for %s\n", p.Plan, firstNonEmpty(p.Repo, "service "+p.Service))
		for _, d := range p.Decisions {
			score := ""
			if cf, ok := d["confidence"].(map[string]any); ok {
				if s, ok := cf["score"].(float64); ok {
					score = fmt.Sprintf("%3.0f%%", s*100)
					if s > 1 {
						score = fmt.Sprintf("%3.0f%%", s)
					}
				}
			}
			fmt.Fprintf(out, "  %-7v %s %s  %v\n", d["action"], score, d["finding_id"], d["reason"])
		}
		if p.AgentNote != "" {
			fmt.Fprintln(out, p.AgentNote)
		}
	}
	applyPlan := func(p plan) error {
		picks := url.Values{}
		want, drop := map[string]bool{}, map[string]bool{}
		for _, id := range splitList(*only) {
			want[id] = true
		}
		for _, id := range splitList(*skip) {
			drop[id] = true
		}
		for _, d := range p.Decisions {
			id := fmt.Sprint(d["finding_id"])
			ticked := fmt.Sprint(d["action"]) != "leave"
			if len(want) > 0 {
				ticked = want[id]
			}
			if ticked && !drop[id] {
				picks.Add("pick", id)
			}
		}
		if len(picks["pick"]) == 0 {
			fmt.Fprintln(out, "Nothing ticked: nothing to apply.")
			return nil
		}
		return c.post(out, "/api/findings/autofix/"+url.PathEscape(p.Plan)+"/apply", picks, true, "applied")
	}
	switch args[0] {
	case "plan":
		if (*repo == "") == (*service == "") {
			return usageError{"autofix plan needs --repo owner/name or --service NAME"}
		}
		var p plan
		if err := c.client(true).post("/api/findings/autofix", url.Values{"repo": {*repo}, "service": {*service}}, &p); err != nil {
			return engineErr(err)
		}
		if *c.asJSON && !*apply {
			return writeJSONOut(out, p)
		}
		show(p)
		if *apply {
			return applyPlan(p)
		}
		fmt.Fprintf(out, "Nothing changes until you apply it: %s autofix apply %s\n", brand.BinaryName, p.Plan)
		return nil
	case "show", "apply":
		if len(pos) != 1 {
			return usage
		}
		var p plan
		if err := c.client(false).get("/api/autofix/"+url.PathEscape(pos[0]), &p); err != nil {
			return engineErr(err)
		}
		if args[0] == "show" {
			if *c.asJSON {
				return writeJSONOut(out, p)
			}
			show(p)
			return nil
		}
		return applyPlan(p)
	}
	return usage
}

// --- Pre-Merge: branch scans on the engine ---

func runScans(args []string, out, errw io.Writer) error {
	usage := usageError{"usage: scans list | scans start --github|--gitlab|--bitbucket owner/name [--branch B] [--public] [--no-wait] | scans forget --id ID | --repo R [--branch B | --all-branches] [--host H]"}
	if len(args) == 0 {
		return usage
	}
	c := newConsoleCmd("scans " + args[0])
	gh := c.fs.String("github", "", "start: a repository on GitHub (owner/name)")
	gl := c.fs.String("gitlab", "", "start: a project on GitLab (group/name), as the person signed in with GitLab")
	bb := c.fs.String("bitbucket", "", "start: a repository on Bitbucket (workspace/name), as the person signed in with Bitbucket")
	branch := c.fs.String("branch", "", "the branch (default: the repository's default branch)")
	public := c.fs.Bool("public", false, "start: a public GitHub repository, read with no sign-in")
	noWait := c.fs.Bool("no-wait", false, "start: return once the scan has started")
	wait := c.fs.Duration("timeout", 20*time.Minute, "start: how long to wait for the scan")
	id := c.fs.String("id", "", "forget: one earlier scan, by id")
	repo := c.fs.String("repo", "", "forget: the repository")
	host := c.fs.String("host", "", "forget: gitlab or bitbucket for a repository read from there")
	all := c.fs.Bool("all-branches", false, "forget: every branch of --repo")
	if _, err := c.parse(args[1:]); err != nil {
		return err
	}
	type scanRow struct {
		ID         string    `json:"id"`
		Repo       string    `json:"repo"`
		Branch     string    `json:"branch"`
		Host       string    `json:"host"`
		At         time.Time `json:"at"`
		By         string    `json:"by"`
		Files      int       `json:"files"`
		Visibility string    `json:"visibility"`
		Findings   any       `json:"findings"`
		// The engine sends counts by severity; the findings themselves are on
		// the Findings page (tomosu findings --repo R).
		Critical int `json:"Critical"`
		High     int `json:"High"`
		Low      int `json:"Low"`
	}
	counts := func(s scanRow) string {
		n := s.Critical + s.High + s.Low
		word := "findings"
		if n == 1 {
			word = "finding"
		}
		return fmt.Sprintf("%d %s (%d critical, %d high, %d low)", n, word, s.Critical, s.High, s.Low)
	}
	var list struct {
		Running []map[string]any `json:"running"`
		Scans   []scanRow        `json:"scans"`
	}
	switch args[0] {
	case "list":
		if err := c.client(false).get("/api/scans", &list); err != nil {
			return engineErr(err)
		}
		if *c.asJSON {
			return writeJSONOut(out, list)
		}
		for _, r := range list.Running {
			fmt.Fprintf(out, "running  %v at %v (%v%%)\n", r["repo"], r["branch"], r["pct"])
		}
		for _, s := range list.Scans {
			fmt.Fprintf(out, "%s  %s at %s  %s  %d files  %s  by %s  %s\n", s.ID, s.Repo, s.Branch, s.At.Local().Format("2006-01-02 15:04"), s.Files, counts(s), s.By, s.Visibility)
		}
		return nil
	case "start":
		var target, want string
		for h, v := range map[string]string{"github": *gh, "gitlab": *gl, "bitbucket": *bb} {
			if v != "" {
				if target != "" {
					return usageError{"scans start takes one of --github, --gitlab or --bitbucket"}
				}
				target, want = v, h
			}
		}
		if target == "" {
			return usage
		}
		cl := c.client(false)
		if want != "github" || !*public {
			se, ok := engineSessionFor(*c.engine)
			if !ok || firstNonEmpty(se.Host, "github") != want {
				return usageError{fmt.Sprintf("scanning a %s branch reads it as you: sign this terminal in first with `%s login %s --engine %s`", forgeTitle(want), brand.BinaryName, want, strings.TrimRight(*c.engine, "/"))}
			}
		}
		form := url.Values{"repo": {target}, "branch": {*branch}}
		if *public {
			form.Set("public", "1")
		}
		var started map[string]any
		since := time.Now().Add(-time.Second)
		if err := cl.post("/scan", form, &started); err != nil {
			return engineErr(err)
		}
		fmt.Fprintf(out, "Scanning %s at %v on %s…\n", target, firstNonEmpty(fmt.Sprint(started["branch"]), *branch), strings.TrimRight(*c.engine, "/"))
		if *noWait {
			return nil
		}
		deadline := time.Now().Add(*wait)
		for time.Now().Before(deadline) {
			time.Sleep(3 * time.Second)
			if err := cl.get("/api/scans", &list); err != nil {
				return engineErr(err)
			}
			for _, s := range list.Scans {
				if strings.EqualFold(s.Repo, target) && s.At.After(since) {
					fmt.Fprintf(out, "Done: %d files, %s. List them with `%s findings --repo %s`.\n", s.Files, counts(s), brand.BinaryName, target)
					return nil
				}
			}
		}
		return codeError{code: exitScanError, msg: "the scan is still running; check later with `" + brand.BinaryName + " scans list`"}
	case "forget":
		form := url.Values{"id": {*id}, "repo": {*repo}, "branch": {*branch}, "host": {*host}}
		switch {
		case *id != "":
			form.Set("scope", "scan")
		case *repo != "" && *all:
			form.Set("scope", "repo")
		case *repo != "" && *branch != "":
			form.Set("scope", "branch")
		default:
			return usage
		}
		return c.post(out, "/scan/forget", form, false, "removed")
	}
	return usage
}

// --- Settings ---

type settingRow struct {
	Key          string
	Value        string
	Source       string
	Group        string
	Secret       bool
	FromEnv      bool
	NeedsRestart bool
}

func runSettings(args []string, out, errw io.Writer) error {
	usage := usageError{"usage: settings list [--group G] | settings get KEY | settings set KEY=VALUE... | settings models [KEY=VALUE...] | settings restart | settings test-index-store [KEY=VALUE...]"}
	if len(args) == 0 {
		return usage
	}
	c := newConsoleCmd("settings " + args[0])
	group := c.fs.String("group", "", "list: only this group (as on the Settings page)")
	pos, err := c.parse(args[1:])
	if err != nil {
		return err
	}
	pairs := func() (url.Values, error) {
		form := url.Values{}
		for _, p := range pos {
			k, v, ok := strings.Cut(p, "=")
			if !ok || strings.TrimSpace(k) == "" {
				return nil, usageError{"expected KEY=VALUE, got " + p}
			}
			form.Set("set."+strings.TrimSpace(k), v)
		}
		return form, nil
	}
	// Which engine answered goes to stderr, so the answer on stdout stays
	// the same to read: an older engine knows fewer settings than this CLI.
	from := strings.TrimRight(*c.engine, "/")
	older := fmt.Sprintf("the engine at %s may be older than this %s (%s)", from, brand.BinaryName, versionLine())
	switch args[0] {
	case "list", "get", "set":
		if !*c.asJSON {
			fmt.Fprintf(errw, "settings on the engine at %s\n", from)
		}
	}
	switch args[0] {
	case "list", "get":
		var resp struct {
			Settings []settingRow `json:"settings"`
		}
		if err := c.client(false).get("/api/settings", &resp); err != nil {
			return engineErr(err)
		}
		rows := resp.Settings[:0]
		for _, s := range resp.Settings {
			if (args[0] == "get" && (len(pos) == 0 || s.Key != pos[0])) || (*group != "" && !strings.EqualFold(s.Group, *group)) {
				continue
			}
			rows = append(rows, s)
		}
		if args[0] == "get" && len(rows) == 0 {
			return usageError{"no such setting; `" + brand.BinaryName + " settings list` shows them all, and " + older}
		}
		if *c.asJSON {
			return writeJSONOut(out, map[string]any{"settings": rows})
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Group < rows[j].Group })
		last := "\x00"
		for _, s := range rows {
			if s.Group != last && args[0] == "list" {
				fmt.Fprintf(out, "\n%s\n", firstNonEmpty(s.Group, "Other"))
				last = s.Group
			}
			v := s.Value
			if s.Secret && v != "" {
				v = "(set)"
			}
			extra := s.Source
			if s.FromEnv {
				extra += ", set by the environment: change it where the engine is started"
			}
			if s.NeedsRestart {
				extra += ", needs a restart"
			}
			fmt.Fprintf(out, "  %s = %s  (%s)\n", s.Key, v, extra)
		}
		return nil
	case "set":
		form, err := pairs()
		if err != nil || len(form) == 0 {
			return usage
		}
		err = c.post(out, "/api/settings", form, false, "saved")
		var ce codeError
		if errors.As(err, &ce) && strings.Contains(ce.msg, "unknown setting") {
			ce.msg += "; " + older
			return ce
		}
		return err
	case "models":
		form, err := pairs()
		if err != nil {
			return err
		}
		var resp struct {
			Models []any `json:"models"`
		}
		if err := c.client(true).post("/api/settings/models", form, &resp); err != nil {
			return engineErr(err)
		}
		if *c.asJSON {
			return writeJSONOut(out, resp)
		}
		for _, m := range resp.Models {
			if mm, ok := m.(map[string]any); ok {
				fmt.Fprintln(out, firstNonEmpty(fmt.Sprint(mm["id"]), fmt.Sprint(mm["name"])))
				continue
			}
			fmt.Fprintln(out, m)
		}
		return nil
	case "restart":
		return c.post(out, "/api/engine/restart", url.Values{}, false, "restarting")
	case "test-index-store":
		form, err := pairs()
		if err != nil {
			return err
		}
		return c.post(out, "/settings/index-store/test", form, true, "the storage answered")
	}
	return usage
}

// --- Connect page: test an integration ---

func runIntegrations(args []string, out, errw io.Writer) error {
	if len(args) < 2 || args[0] != "test" || strings.HasPrefix(args[1], "-") {
		return usageError{"usage: integrations test github|gitlab|bitbucket"}
	}
	c := newConsoleCmd("integrations test")
	if _, err := c.parse(args[2:]); err != nil {
		return err
	}
	return c.post(out, "/api/integrations/"+url.PathEscape(args[1])+"/test", url.Values{}, true, "the connection works")
}

// --- Tomosu cloud: PRI sign-up, sync, past scans ---

func runCloudEngine(action string, args []string, out, errw io.Writer) error {
	c := newConsoleCmd("cloud " + action)
	provider := c.fs.String("provider", "github", "login: sign up with google or github")
	repo := c.fs.String("repo", "", "backfill: the repository whose saved scans to score")
	noBrowser := c.fs.Bool("no-browser", false, "login: only print the address to open")
	wait := c.fs.Duration("timeout", 10*time.Minute, "login: how long to wait")
	if _, err := c.parse(args); err != nil {
		return err
	}
	switch action {
	case "login":
		var resp struct {
			Open string `json:"open"`
		}
		cl := c.client(false)
		if err := cl.post("/pri/start", url.Values{"provider": {*provider}}, &resp); err != nil {
			return engineErr(err)
		}
		fmt.Fprintf(out, "Sign up for %s cloud in your browser:\n  %s\n", brand.DisplayName, resp.Open)
		if !*noBrowser {
			browserOpener(resp.Open)
		}
		deadline := time.Now().Add(*wait)
		for time.Now().Before(deadline) {
			time.Sleep(3 * time.Second)
			var prof struct {
				Plan    string         `json:"plan"`
				Account map[string]any `json:"tomosu_account"`
			}
			if cl.get("/api/profile", &prof) == nil && prof.Account != nil && prof.Account["signed_in_at"] != nil {
				fmt.Fprintf(out, "Signed in to %s cloud as %v (plan: %s).\n", brand.DisplayName, prof.Account["email"], prof.Plan)
				return nil
			}
		}
		return codeError{code: exitScanError, msg: "timed out waiting for the sign-up; check with `" + brand.BinaryName + " profile`"}
	case "sync":
		return c.post(out, "/pri/sync", url.Values{}, false, "updating the score")
	case "backfill":
		if *repo == "" {
			return usageError{"usage: cloud backfill --repo owner/name   (scores the saved scans of a repository)"}
		}
		return c.post(out, "/pri/backfill", url.Values{"repo": {*repo}}, true, "scored")
	case "logout":
		return c.post(out, "/pri/signout", url.Values{}, false, "signed out")
	}
	return usageError{"usage: cloud login|sync|backfill|logout --engine URL"}
}

// --- Pro rules, profile, dashboard, background tasks ---

func runProRules(args []string, out, errw io.Writer) error {
	action := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	c := newConsoleCmd("prorules " + action)
	if _, err := c.parse(args); err != nil {
		return err
	}
	if action == "update" {
		return c.post(out, "/prorules/refresh", url.Values{}, true, "Pro rules are up to date")
	}
	if action != "list" {
		return usageError{"usage: prorules [list] | prorules update"}
	}
	var resp struct {
		Entitled  bool             `json:"entitled"`
		Active    bool             `json:"active"`
		Version   string           `json:"version"`
		ExpiresAt any              `json:"expires_at"`
		Checks    int              `json:"checks"`
		Rules     []map[string]any `json:"rules"`
	}
	if err := c.client(false).get("/api/prorules", &resp); err != nil {
		return engineErr(err)
	}
	if *c.asJSON {
		return writeJSONOut(out, resp)
	}
	if !resp.Entitled {
		fmt.Fprintf(out, "No Pro rules: this engine is not signed in to a Pro account (%s cloud login).\n", brand.BinaryName)
		return nil
	}
	fmt.Fprintf(out, "Pro rules %s: %d checks, active %v, expire %v\n", resp.Version, resp.Checks, resp.Active, resp.ExpiresAt)
	for _, r := range resp.Rules {
		fmt.Fprintf(out, "  %v  %v  (%v)\n", r["id"], r["name"], r["category"])
	}
	return nil
}

// runShow prints a console page's data: profile, dashboard, tasks.
func runShow(name, path string, args []string, out io.Writer) error {
	c := newConsoleCmd(name)
	if _, err := c.parse(args); err != nil {
		return err
	}
	var resp map[string]any
	if err := c.client(false).get(path, &resp); err != nil {
		return engineErr(err)
	}
	if *c.asJSON {
		return writeJSONOut(out, resp)
	}
	switch name {
	case "profile":
		fmt.Fprintf(out, "Plan: %v\n", resp["plan"])
		if a, ok := resp["tomosu_account"].(map[string]any); ok && a != nil {
			fmt.Fprintf(out, "%s cloud: %v (signed in with %v)\n", brand.DisplayName, a["email"], a["provider"])
		} else {
			fmt.Fprintf(out, "%s cloud: not signed in (`%s cloud login`)\n", brand.DisplayName, brand.BinaryName)
		}
	case "tasks":
		ts, _ := resp["tasks"].([]any)
		if len(ts) == 0 {
			fmt.Fprintln(out, "Nothing running.")
		}
		for _, t := range ts {
			if m, ok := t.(map[string]any); ok {
				fmt.Fprintf(out, "%v  %v  %v%%  %v\n", m["id"], m["label"], m["pct"], m["step"])
			}
		}
	default:
		if d, ok := resp["Dashboard"].(map[string]any); ok {
			if h, ok := d["headline"].(map[string]any); ok {
				keys := make([]string, 0, len(h))
				for k := range h {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					fmt.Fprintf(out, "%-28s %v\n", k, h[k])
				}
				return nil
			}
		}
		return writeJSONOut(out, resp)
	}
	return nil
}

// --- Contributions page ---

func runContribAction(action string, args []string, out io.Writer) error {
	c := newConsoleCmd("contrib " + action)
	signoff := c.fs.String("signoff", "", "apply: DCO sign-off, \"Name <email>\" (default: your last one, or your sign-in)")
	pos, err := c.parse(args)
	if err != nil {
		return err
	}
	switch {
	case action == "list":
		var resp struct {
			Contributions []map[string]any `json:"contributions"`
		}
		if err := c.client(false).get("/api/contributions", &resp); err != nil {
			return engineErr(err)
		}
		if *c.asJSON {
			return writeJSONOut(out, resp)
		}
		for _, x := range resp.Contributions {
			fmt.Fprintf(out, "%v  %-9v %v  %v\n", x["ID"], x["Status"], x["Title"], x["URL"])
		}
		return nil
	case action == "correct" && len(pos) == 1:
		return c.post(out, "/api/contributions/correct", url.Values{"finding": {pos[0]}}, true, "corrected rule saved in shadow")
	case action == "propose" && len(pos) == 1:
		return c.post(out, "/api/contributions/propose", url.Values{"pattern": {pos[0]}}, true, "rule made in shadow")
	case action == "apply" && len(pos) == 1:
		return c.post(out, "/api/contributions/auto/"+url.PathEscape(pos[0])+"/apply", url.Values{"signoff": {*signoff}}, true, "contribution sent")
	}
	return usageError{"usage: contrib list | contrib correct <finding-id> | contrib propose <pattern> | contrib apply <plan-id> [--signoff \"Name <email>\"]"}
}

// --- Community Rules: one rule on the engine ---

func runRulesCatalog(args []string, out, errw io.Writer) error {
	usage := usageError{"usage: rules catalog list [--status S] | rules catalog customize|test|save <rule-id> [--file check.yaml] | rules catalog rollback <rule-id> --version N"}
	if len(args) == 0 {
		return usage
	}
	c := newConsoleCmd("rules catalog " + args[0])
	status := c.fs.String("status", "", "list: only this status (active, shadow, candidate, retired)")
	file := c.fs.String("file", "", "test, save: the rule's check.yaml")
	version := c.fs.String("version", "", "rollback: the version to go back to")
	pos, err := c.parse(args[1:])
	if err != nil {
		return err
	}
	if args[0] == "list" {
		var resp struct {
			Rules []map[string]any `json:"rules"`
		}
		if err := c.client(false).get("/api/rules/catalog", &resp); err != nil {
			return engineErr(err)
		}
		rows := resp.Rules[:0]
		for _, r := range resp.Rules {
			if *status == "" || strings.EqualFold(fmt.Sprint(r["Status"]), *status) {
				rows = append(rows, r)
			}
		}
		if *c.asJSON {
			return writeJSONOut(out, map[string]any{"rules": rows})
		}
		for _, r := range rows {
			fmt.Fprintf(out, "%-9v %-10v %v  %v\n", r["Status"], r["Tier"], r["ID"], r["Name"])
		}
		fmt.Fprintf(out, "%d rule(s)\n", len(rows))
		return nil
	}
	if len(pos) != 1 {
		return usage
	}
	base := "/api/rules/catalog/" + url.PathEscape(pos[0])
	form := url.Values{}
	switch args[0] {
	case "customize":
		return c.post(out, base+"/customize", form, false, "copied to your custom rules")
	case "test", "save":
		if *file == "" {
			return usage
		}
		b, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		form.Set("yaml", string(b))
		return c.post(out, base+"/"+args[0], form, true, args[0]+" done")
	case "rollback":
		if *version == "" {
			return usage
		}
		form.Set("version", *version)
		return c.post(out, base+"/rollback", form, false, "rolled back")
	}
	return usage
}

// --- through-the-engine variants of existing commands ---

// memoryResetOnEngine is the Memory page's Reset.
func memoryResetOnEngine(args []string, out io.Writer) error {
	c := newConsoleCmd("memory reset")
	yes := c.fs.Bool("yes", false, "reset without asking")
	if _, err := c.parse(args); err != nil {
		return err
	}
	if !*yes {
		return usageError{"memory reset deletes what the agent remembers on " + strings.TrimRight(*c.engine, "/") + ": add --yes"}
	}
	return c.post(out, "/api/memory/reset", url.Values{"confirm": {"reset"}}, false, "memory reset")
}

// keysOnEngine is Settings → Access keys on a running engine.
func keysOnEngine(action string, args []string, out io.Writer) error {
	c := newConsoleCmd("keys " + action)
	name := c.fs.String("name", "", "create: what the key is for")
	scope := c.fs.String("scope", "admin", "create: read, write or admin")
	expires := c.fs.String("expires", "never", "create: 30d, a date, or never")
	pos, err := c.parse(args)
	if err != nil {
		return err
	}
	cl := c.client(false)
	var resp map[string]any
	switch {
	case action == "create" && *name != "":
		if err := cl.post("/api/keys", url.Values{"name": {*name}, "scope": {*scope}, "expires": {*expires}}, &resp); err != nil {
			return engineErr(err)
		}
		if *c.asJSON {
			return writeJSONOut(out, resp)
		}
		fmt.Fprintf(out, "Key %v created. Copy it now; it is not shown again:\n%v\n", resp["name"], resp["key"])
		return nil
	case action == "list":
		if err := cl.get("/api/keys", &resp); err != nil {
			return engineErr(err)
		}
		return writeJSONOut(out, resp)
	case action == "revoke" && len(pos) == 1:
		if err := cl.del("/api/keys/"+url.PathEscape(pos[0]), &resp); err != nil {
			return engineErr(err)
		}
		return c.answer(out, resp, "revoked")
	}
	return usageError{"usage: keys create --name NAME | keys list | keys revoke ID  (with --engine URL)"}
}
