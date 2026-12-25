// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// explain, fix accept, fix reject, and the engine
// client scan --engine uses.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/tomosuai/tomosu/engine/agentmem"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tomosuai/tomosu/engine/explain"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
	"github.com/tomosuai/tomosu/engine/internal/safepath"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
)

// --- local scans shared by explain and fix ---

type localScan struct {
	src      *ruleSource
	idx      *indexer.Index
	findings []finding.Finding
	root     string
}

func (l *localScan) checks() map[string]*rules.Check {
	m := map[string]*rules.Check{}
	for _, c := range l.src.checks {
		m[c.ID] = c
	}
	return m
}

func (l *localScan) find(id string) *finding.Finding {
	for i := range l.findings {
		if l.findings[i].ID == id {
			return &l.findings[i]
		}
	}
	return nil
}

// scanLocal indexes root and runs pre-merge checks with fixes. repo, when
// set, is recorded instead of the git origin, so finding ids match those of
// an engine that received this repository's index under that name.
func scanLocal(root, repo, rulesFlag string, ef engineFlags, errw io.Writer, includeTests bool) (*localScan, error) {
	src, err := loadRules(rulesFlag, ef, errw)
	if err != nil {
		return nil, err
	}
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return nil, err
	}
	gitRepo, commit := premerge.GitInfo(root)
	idx, err := premerge.IndexRepo(context.Background(), root, premerge.IndexOptions{Repo: firstNonEmpty(repo, gitRepo), Commit: commit, SkipTests: !includeTests})
	if err != nil {
		return nil, err
	}
	res, err := premerge.Evaluate(context.Background(), ev, src.checks, idx, premerge.Options{IncludeTests: includeTests, RulesVersion: src.version, SourceRoot: root})
	if err != nil {
		return nil, err
	}
	return &localScan{src: src, idx: idx, findings: res.Findings, root: root}, nil
}

// --- engine client ---

type engineClient struct {
	base, token string
	// session is this terminal's sign-in with the engine (login --engine),
	// used when no key was given: commands then act as the person.
	session, csrf string
	http          *http.Client
}

// keyOnly makes commands use the key in the environment and never this
// computer's terminal sign-in: set by the MCP server when it acts with a
// key it was given (each HTTP request's own, or --token), so one person's
// sign-in is never borrowed for another's request.
var keyOnly atomic.Bool

// newEngineClient talks to a running engine. A key given here (--token) wins;
// otherwise this terminal's sign-in with that engine, if any; otherwise the
// key in the environment.
func newEngineClient(base, token string) *engineClient {
	c := &engineClient{base: strings.TrimRight(base, "/"), token: token, http: safehttp.Guard(&http.Client{Timeout: 15 * time.Second})}
	if c.token == "" && keyOnly.Load() {
		c.token = os.Getenv(brand.Env("UI_TOKEN"))
		return c
	}
	if c.token == "" {
		if se, ok := engineSessionFor(c.base); ok {
			c.session, c.csrf = se.Session, se.CSRF
		} else {
			c.token = os.Getenv(brand.Env("UI_TOKEN"))
		}
	}
	return c
}

// signedIn says whether requests carry a person's sign-in (not a key).
func (c *engineClient) signedIn() bool { return c.session != "" }

func (c *engineClient) do(method, path string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	switch {
	case c.token != "":
		req.Header.Set("Authorization", "Bearer "+c.token)
	case c.session != "":
		req.AddCookie(&http.Cookie{Name: "eng_session", Value: c.session})
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("engine at %s: %w", c.base, err)
	}
	return resp, nil
}

func (c *engineClient) get(path string, v any) error {
	resp, err := c.do(http.MethodGet, path, nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return c.decode(resp, v)
}

// raw returns a response body as is (text and CSV reports).
func (c *engineClient) raw(path string) ([]byte, error) {
	resp, err := c.do(http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, c.unauthorized(resp)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("engine at %s: %s: %s", c.base, resp.Status, strings.TrimSpace(string(b)))
	}
	return b, nil
}

// unauthorized is a 401 said for a terminal. The engine's own message is
// for the console ("unlock this browser"), which a terminal cannot do.
func (c *engineClient) unauthorized(resp *http.Response) error {
	var how string
	switch {
	case c.token != "":
		how = "the key was not accepted: check --token or " + brand.Env("UI_TOKEN")
	case c.session != "":
		how = fmt.Sprintf("this terminal's sign-in was not accepted: sign in again with `%s login github --engine %s`, or pass --token <start-up key> (or set %s)",
			brand.BinaryName, c.base, brand.Env("UI_TOKEN"))
	default:
		how = fmt.Sprintf("this needs a key: pass --token <start-up key> (or set %s), or sign this terminal in with `%s login github --engine %s`",
			brand.Env("UI_TOKEN"), brand.BinaryName, c.base)
	}
	return fmt.Errorf("engine at %s answered %s: %s", c.base, resp.Status, how)
}

// decode reads the engine's answer into v.
func (c *engineClient) decode(resp *http.Response, v any) error {
	if resp.StatusCode == http.StatusUnauthorized {
		return c.unauthorized(resp)
	}
	return decodeEngine(resp, v)
}

func (c *engineClient) post(path string, form url.Values, v any) error {
	resp, err := c.do(http.MethodPost, path, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return c.decode(resp, v)
}

func (c *engineClient) del(path string, v any) error {
	resp, err := c.do(http.MethodDelete, path, nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return c.decode(resp, v)
}

func decodeEngine(resp *http.Response, v any) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		return fmt.Errorf("engine answered %s: %s", resp.Status, firstNonEmpty(e.Error, strings.TrimSpace(string(body))))
	}
	if v == nil || len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	return json.Unmarshal(body, v)
}

type engineItem struct {
	Finding   finding.Finding `json:"finding"`
	Reasoning []explain.Step  `json:"reasoning"`
}

func (c *engineClient) item(id string) (*engineItem, error) {
	var out engineItem
	if err := c.get("/api/findings/"+url.PathEscape(id), &out); err != nil {
		return nil, err
	}
	// The API embeds the finding with its reaction; decode the finding part.
	return &out, nil
}

// runtimeFindings returns the engine's active runtime findings.
func (c *engineClient) runtimeFindings() ([]finding.Finding, error) {
	var out struct {
		Findings []finding.Finding `json:"findings"`
	}
	err := c.get("/api/runtime/findings?status=active", &out)
	return out.Findings, err
}

// --- commands ---

func runExplain(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("explain", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	engine := fs.String("engine", "", "ask a running engine (e.g. http://localhost:7600) instead of scanning a checkout")
	rulesFlag := fs.String("rules", "", "rules directory or signed bundle")
	repo := fs.String("repo", "", "repository name to record, so ids match the engine's (default: git origin)")
	asJSON := fs.Bool("json", false, "print the reasoning as JSON")
	cf := configFlag(fs)
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageError{"usage: explain [flags] <finding-id> [path]"}
	}
	_, cfgRoot, err := findingConfig(fs, *cf, len(pos) == 2, *engine != "", errw)
	if err != nil {
		return err
	}
	id := pos[0]
	if *engine != "" {
		it, err := newEngineClient(*engine, "").item(id)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSONOut(out, it)
		}
		printTrail(out, it.Finding, it.Reasoning)
		return nil
	}
	root := firstNonEmpty(cfgRoot, ".")
	if len(pos) == 2 {
		root = pos[1]
	}
	ls, err := scanLocal(root, *repo, *rulesFlag, ef, errw, true)
	if err != nil {
		return err
	}
	f := ls.find(id)
	if f == nil {
		return notFound(id, root)
	}
	withMemory(f, ef)
	if *asJSON {
		return writeJSONOut(out, map[string]any{"finding": f, "reasoning": explain.Trail(*f, ls.checks()[f.CheckID])})
	}
	explain.Text(out, *f, ls.checks()[f.CheckID])
	return nil
}

// withMemory adds what model assist last did with a finding (from local
// memory) so explain shows every agent step. explain itself never calls a
// model.
func withMemory(f *finding.Finding, ef engineFlags) {
	es, err := agentmem.Open(ef.dir(), 0).Load()
	if err != nil || len(es) == 0 {
		return
	}
	var last *agentmem.Entry
	for i := range es {
		if es[i].FindingID == f.ID && es[i].Kind != agentmem.KindRun {
			last = &es[i]
		}
	}
	if last == nil {
		return
	}
	f.Model = &finding.ModelNote{Verdict: last.Verdict, Reason: last.Reason,
		Steps: append(last.Steps, "recorded "+last.At.Format("2006-01-02 15:04")+" in local agent memory")}
}

func printTrail(out io.Writer, f finding.Finding, steps []explain.Step) {
	fmt.Fprintf(out, "%s  [%s]\n\n", f.ID, f.Origin.Label())
	for i, s := range steps {
		fmt.Fprintf(out, "%d. %s\n", i+1, s.Title)
		for _, l := range s.Lines {
			fmt.Fprintf(out, "   %s\n", l)
		}
		fmt.Fprintln(out)
	}
	if f.Fix.DropIn() {
		fmt.Fprintln(out, "Change:")
		fmt.Fprint(out, f.Fix.Patch)
	}
}

func notFound(id, root string) error {
	return codeError{code: exitScanError, msg: fmt.Sprintf("no finding %s in %s; ids change when the code they point at changes, so run scan again for the current ids", id, root)}
}

func writeJSONOut(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func runFix(args []string, out, errw io.Writer) error {
	if len(args) > 0 && args[0] == "draft" {
		return runFixDraft(args[1:], out, errw)
	}
	if len(args) > 0 && args[0] == "timeline" {
		return runFixTimeline(args[1:], out, errw)
	}
	if len(args) > 0 && args[0] == "prs" {
		return runFixPRs(args[1:], out, errw)
	}
	if len(args) > 0 {
		switch args[0] {
		case "accept-all", "reject-all":
			return runFixBulk(args[0], args[1:], out)
		case "pr":
			return runFixBatchPR(args[1:], out)
		case "revert":
			return runFixRevert(args[1:], out)
		case "gate":
			return runFixGate(args[1:], out)
		}
	}
	if len(args) == 0 || (args[0] != "accept" && args[0] != "reject") {
		return usageError{"usage: fix accept|reject|draft|prs|timeline [flags] <finding-id> [path] | fix accept-all|reject-all|pr --repo R | fix revert <finding-id> | fix gate apply|use"}
	}
	action := args[0]
	fs := flag.NewFlagSet("fix "+action, flag.ContinueOnError)
	ef := addEngineFlags(fs)
	engine := fs.String("engine", "", "running engine to record the decision with (e.g. http://localhost:7600)")
	token := fs.String("token", "", "the engine's UI token (env "+brand.Env("UI_TOKEN")+")")
	rulesFlag := fs.String("rules", "", "rules directory or signed bundle")
	repo := fs.String("repo", "", "repository name to record, so ids match the engine's (default: the engine's, else git origin)")
	reason := fs.String("reason", "", "reject reason: "+strings.Join(graph.RejectReasons, ", "))
	note := fs.String("note", "", "a note kept with the decision (never sent anywhere)")
	dryRun := fs.Bool("dry-run", false, "show the change without writing it")
	yes := fs.Bool("yes", false, "write an AI-drafted change without asking (only after you have reviewed it)")
	noModel := fs.Bool("no-model", false, "do not ask your model for a fix when the rules have none")
	openPR := fs.Bool("pr", false, "open the fix as a pull or merge request as you, instead of changing your checkout (GitHub with 'login github'; GitHub, GitLab or Bitbucket through --engine after 'login <host> --engine')")
	cf := configFlag(fs)
	pos, err := parseAnywhere(fs, args[1:])
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageError{"usage: fix " + action + " [flags] <finding-id> [path]"}
	}
	fileCfg, cfgRoot, err := findingConfig(fs, *cf, len(pos) == 2, *engine != "", errw)
	if err != nil {
		return err
	}
	id := pos[0]
	root := firstNonEmpty(cfgRoot, ".")
	if len(pos) == 2 {
		root = pos[1]
	}
	if action == "reject" && !graph.ValidReason(*reason) {
		return usageError{"--reason must be one of " + strings.Join(graph.RejectReasons, ", ")}
	}
	var client *engineClient
	var remote *engineItem
	if *engine != "" {
		client = newEngineClient(*engine, *token)
		if remote, err = client.item(id); err != nil {
			return err
		}
		if *repo == "" {
			*repo = remote.Finding.Location.Repo
		}
	}
	reaction := graph.Reaction{FindingID: id, Reaction: graph.ReactionRejected, Reason: *reason, Note: *note, Source: "cli", At: time.Now().UTC()}
	if action == "reject" {
		if remote != nil {
			reaction.CheckID = remote.Finding.CheckID
		} else if ls, err := scanLocal(root, *repo, *rulesFlag, ef, errw, true); err == nil {
			if f := ls.find(id); f != nil {
				reaction.CheckID = f.CheckID
			} else {
				return notFound(id, root)
			}
		} else {
			return err
		}
		return record(out, ef, client, reaction, "rejected; it will not be shown again unless the code changes")
	}

	reaction.Reaction, reaction.Reason = graph.ReactionAccepted, ""
	// Runtime findings with no code change attached have nothing to apply here.
	if remote != nil && remote.Finding.Origin == finding.OriginRuntime && !remote.Finding.Fix.HasChange() {
		reaction.CheckID = remote.Finding.CheckID
		fmt.Fprintln(out, "This is a production signal with no code change attached. What to do:")
		fmt.Fprintf(out, "  %s\n", firstNonEmpty(remote.Finding.Reasoning.WhyThisFix, remote.Finding.Risk))
		return record(out, ef, client, reaction, "accepted")
	}
	if *openPR {
		if client != nil && client.signedIn() {
			// Signed in to the engine (login --engine): the engine opens the
			// pull or merge request as the person, on GitHub, GitLab or
			// Bitbucket, exactly as Accept in the console does.
			return acceptOnEngine(out, client, id, *note, *dryRun)
		}
		return acceptAsPR(out, errw, ef, client, remote, reaction, root, *repo, *rulesFlag, *dryRun)
	}
	ls, err := scanLocal(root, *repo, *rulesFlag, ef, errw, true)
	if err != nil {
		return err
	}
	f := ls.find(id)
	if f == nil {
		if remote != nil {
			return codeError{code: exitScanError, msg: fmt.Sprintf("%s is in the engine but not in %s: check out the code the engine indexed (%s @ %s), or pass --repo if the name differs",
				id, root, remote.Finding.Location.Repo, remote.Finding.Location.Commit)}
		}
		return notFound(id, root)
	}
	reaction.CheckID = f.CheckID
	if !f.Fix.DropIn() {
		// With the user's own model configured, ask it for a fix, show it,
		// and write it only after the person confirms.
		if mc := modelSettings(fileCfg); mc.Enabled() && !*noModel {
			applied, err := acceptDraft(context.Background(), out, errw, ls, f, mc, acceptOptions{dryRun: *dryRun, yes: *yes})
			if err != nil || !applied {
				return err
			}
			reaction.Note = firstNonEmpty(reaction.Note, "ai-drafted")
			return record(out, ef, client, reaction, "accepted")
		}
		fmt.Fprintln(out, "There is no drop-in change for this one. What to do:")
		if f.Fix != nil {
			fmt.Fprintf(out, "  %s\n", f.Fix.Guidance)
			if f.Fix.NoDropIn != "" {
				fmt.Fprintf(out, "  (no drop-in change: %s)\n", f.Fix.NoDropIn)
			}
		}
		fmt.Fprintf(out, "  Your own model can draft one: %s fix draft %s (off unless you configure a provider)\n", brand.BinaryName, id)
		if *dryRun {
			return nil
		}
		return record(out, ef, client, reaction, "accepted")
	}
	fmt.Fprint(out, f.Fix.Patch)
	if *dryRun {
		fmt.Fprintln(out, "\n(dry run: nothing written)")
		return nil
	}
	path, err := safepath.Join(ls.root, f.Location.File)
	if err != nil {
		return err
	}
	if err := applyEdits(path, f.Fix.Edits); err != nil {
		return err
	}
	fmt.Fprintf(out, "\napplied to %s; review it, run your tests, then commit (the change is unverified until they pass)\n", path)
	return record(out, ef, client, reaction, "accepted")
}

func record(out io.Writer, ef engineFlags, client *engineClient, r graph.Reaction, what string) error {
	return recordWith(out, ef, client, r, what, nil)
}

// recordWith is record with extra form values for the engine (a pull
// request the CLI opened).
func recordWith(out io.Writer, ef engineFlags, client *engineClient, r graph.Reaction, what string, extra url.Values) error {
	if err := recordReaction(ef, r); err != nil {
		return fmt.Errorf("recording the decision: %w", err)
	}
	logEvents(ef.dir(), nil, reactionEvent(r, nil, "cli"))
	if client != nil {
		path := "/api/findings/" + url.PathEscape(r.FindingID) + "/accept"
		if r.Reaction == graph.ReactionRejected {
			path = "/api/findings/" + url.PathEscape(r.FindingID) + "/reject"
		}
		var resp map[string]any
		// pr=0: the checkout was changed here; the engine opens no pull
		// request of its own (extra says otherwise for one the CLI opened).
		form := url.Values{"reason": {r.Reason}, "note": {r.Note}, "source": {"cli"}, "pr": {"0"}}
		for k, v := range extra {
			form[k] = v
		}
		if err := client.post(path, form, &resp); err != nil {
			return fmt.Errorf("recorded locally, but the engine did not accept it: %w", err)
		}
		fmt.Fprintf(out, "%s %s (recorded here and in the engine)\n", r.FindingID, what)
		return nil
	}
	fmt.Fprintf(out, "%s %s\n", r.FindingID, what)
	return nil
}

// applyEdits writes a fix's insertions into path atomically.
func applyEdits(path string, edits []finding.TextEdit) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	starts := []int{0}
	for i, b := range src {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	es := make([]fixspec.Edit, 0, len(edits))
	for _, e := range edits {
		if e.Line < 1 || e.Line > len(starts) {
			return errors.New("the file changed since the fix was computed; run the command again")
		}
		off := starts[e.Line-1] + e.Col - 1
		if off > len(src) {
			return errors.New("the file changed since the fix was computed; run the command again")
		}
		es = append(es, fixspec.Edit{Offset: off, Text: e.Text})
	}
	newSrc, err := fixes.Apply(src, es)
	if err != nil {
		return err
	}
	return writeAtomic(path, newSrc)
}

// acceptOnEngine is Accept in the console, from the terminal: the engine
// records it and opens the pull or merge request as the signed-in person.
func acceptOnEngine(out io.Writer, client *engineClient, id, note string, dryRun bool) error {
	if dryRun {
		fmt.Fprintf(out, "would accept %s on %s and open its pull or merge request as you (dry run: nothing sent)\n", id, client.base)
		return nil
	}
	var resp struct {
		Message     string `json:"message"`
		PullRequest *struct {
			URL  string `json:"url"`
			Note string `json:"note"`
		} `json:"pull_request"`
	}
	if err := client.post("/api/findings/"+url.PathEscape(id)+"/accept", url.Values{"note": {note}, "source": {"cli"}, "pr": {"1"}}, &resp); err != nil {
		return err
	}
	fmt.Fprintln(out, firstNonEmpty(resp.Message, id+" accepted"))
	if resp.PullRequest != nil && resp.PullRequest.URL != "" {
		fmt.Fprintln(out, resp.PullRequest.URL)
	}
	return nil
}
