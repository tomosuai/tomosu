package main

// explain, fix accept, fix reject (CLAUDE.md §6.4a, §6.4c), and the engine
// client scan --engine uses.

import (
	"bufio"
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
	"path/filepath"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/explain"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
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

// --- reactions recorded locally (the CLI's own data directory) ---

func reactionsFile(ef engineFlags) string { return filepath.Join(ef.dir(), "reactions.jsonl") }

func recordReaction(ef engineFlags, r graph.Reaction) error {
	p := reactionsFile(ef)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, _ := json.Marshal(r)
	_, err = f.Write(append(b, '\n'))
	return err
}

// localReactions returns the latest reaction per finding id.
func localReactions(ef engineFlags) map[string]graph.Reaction {
	out := map[string]graph.Reaction{}
	f, err := os.Open(reactionsFile(ef))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r graph.Reaction
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.FindingID != "" {
			out[r.FindingID] = r
		}
	}
	return out
}

// --- engine client ---

type engineClient struct {
	base, token string
	http        *http.Client
}

func newEngineClient(base, token string) *engineClient {
	return &engineClient{base: strings.TrimRight(base, "/"), token: firstNonEmpty(token, os.Getenv(brand.Env("UI_TOKEN"))),
		http: &http.Client{Timeout: 15 * time.Second}}
}

func (c *engineClient) get(path string, v any) error {
	resp, err := c.http.Get(c.base + path)
	if err != nil {
		return fmt.Errorf("engine at %s: %w", c.base, err)
	}
	defer resp.Body.Close()
	return decodeEngine(resp, v)
}

// raw returns a response body as is (text and CSV reports).
func (c *engineClient) raw(path string) ([]byte, error) {
	resp, err := c.http.Get(c.base + path)
	if err != nil {
		return nil, fmt.Errorf("engine at %s: %w", c.base, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("engine at %s: %s: %s", c.base, resp.Status, strings.TrimSpace(string(b)))
	}
	return b, nil
}

func (c *engineClient) post(path string, form url.Values, v any) error {
	req, err := http.NewRequest(http.MethodPost, c.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("engine at %s: %w", c.base, err)
	}
	defer resp.Body.Close()
	return decodeEngine(resp, v)
}

func decodeEngine(resp *http.Response, v any) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		return fmt.Errorf("engine answered %s: %s", resp.Status, firstNonEmpty(e.Error, strings.TrimSpace(string(body))))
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
	if len(args) == 0 || (args[0] != "accept" && args[0] != "reject") {
		return usageError{"usage: fix accept|reject|draft|prs|timeline [flags] <finding-id> [path]"}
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
	openPR := fs.Bool("pr", false, "open a fix pull request on GitHub as you, with auto-merge, instead of changing your checkout (needs `login github`)")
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
	path := filepath.Join(ls.root, filepath.FromSlash(f.Location.File))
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
		form := url.Values{"reason": {r.Reason}, "note": {r.Note}, "source": {"cli"}}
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
