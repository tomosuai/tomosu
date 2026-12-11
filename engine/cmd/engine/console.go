// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// The running engine's console (ui.Console): settings, the rules catalogue
// and editor, integrations, contributions, indexes and setup health, backed
// by the config file, .env, the data folder and the operations log.

import (
	"context"
	"fmt"
	"github.com/tomosuai/tomosu/engine/accesskeys"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/fixsafety"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexsync"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/prorules"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/ruletest"
	"github.com/tomosuai/tomosu/engine/signals"
	"github.com/tomosuai/tomosu/engine/ui"
)

type console struct {
	cfgFile string // the config file settings are saved to
	dataDir string
	evlog   *events.Store
	live    *liveRules
	eval    *rules.Evaluator
	code    *codestore.Store
	recs    *book.Book
	store   *graph.Store
	puller  *indexsync.Puller
	// indexDir is the folder the running engine reads code indexes from.
	indexDir string
	view     *runtimeView
	tokenSet bool
	// pro keeps the Pro rules current; nil until the engine has set it up.
	pro *prorules.Manager
	// signals is the running engine's learning signals (nil in tests and
	// one-shot commands): a save that turns sharing on or off drops what
	// was recorded until then.
	signals *signalsService
	mu      sync.Mutex
}

func (c *console) customDir() string   { return filepath.Join(c.dataDir, "custom-rules") }
func (c *console) proposedDir() string { return filepath.Join(c.dataDir, "proposed-rules") }

// current reads the settings as they are now on disk and in the environment.
func (c *console) current() *config.Config {
	if p := c.settingsFile(); p != "" {
		if _, err := os.Stat(p); err == nil {
			cfg, err := config.Load(p)
			if err == nil {
				return cfg
			}
			// A broken file never turns sharing back on: nothing is sent
			// to the cloud until it is fixed.
			return rejectedDefault(err.Error())
		}
	}
	wd, _ := os.Getwd()
	if config.EnvConfigured() {
		cfg, err := config.FromEnvironment(wd)
		if err == nil {
			return cfg
		}
		return rejectedDefault(err.Error())
	}
	return config.Default(wd)
}

// --- events and digest ---

func (c *console) Events(f events.Filter) ([]events.Event, error) {
	if c.evlog == nil {
		return nil, nil
	}
	return c.evlog.Query(f)
}

func (c *console) Facets() ([]string, []string, []string) {
	if c.evlog == nil {
		return nil, nil, nil
	}
	return c.evlog.Facets()
}

func (c *console) Digest(since time.Time) *agentmem.Digest {
	cfg := c.current()
	if !cfg.LLM.Enabled {
		return nil
	}
	es, _ := agentmem.Open(c.dataDir, cfg.LLM.MemoryDays).Load()
	var rs []agentmem.Reaction
	if m, err := c.store.LatestReactions(); err == nil {
		for _, r := range m {
			rs = append(rs, agentmem.Reaction{FindingID: r.FindingID, CheckID: r.CheckID, Reaction: r.Reaction, Reason: r.Reason, At: r.At})
		}
	}
	d := agentmem.BuildDigest(es, rs, since, time.Now())
	return &d
}

// --- settings ---

var settingGroups = map[string]string{"llm": finding.Agent(), "index": "Index", "run": "Runtime (run)", "integrations": "Code hosts", "contrib": "Contributions", "cloud": brand.DisplayName + " cloud"}

// liveSetting reports a setting the engine reads each time it is used, so a
// change applies at once and needs no restart. Of the cloud settings, the
// switches of what may be sent are read at every call (the cloud link, the
// learning signals and fix safety read the settings as they are now); the
// address, proxy, certificate authorities, timeout, intervals, the PRI
// channel, the machine key and the license key are read at start.
func liveSetting(key string) bool {
	switch key {
	case "cloud.enabled", "cloud.channels.signals", "cloud.channels.identity", "cloud.channels.outcomes":
		return true
	// The agent's schedule and daily budget and the ingest switch are read
	// as they are now on every pass.
	case "llm.runtime_schedule", "llm.runtime_min_severity", "llm.runtime_signals", "llm.max_daily_calls", "llm.max_daily_tokens", "run.ingest":
		return true
	}
	return strings.HasPrefix(key, "ci_gate.")
}

// sharingState is what may be sent with cfg: the learning signals, and
// their identity part.
func sharingState(cfg *config.Config, dataDir string) [2]bool {
	return [2]bool{signalsAllowed(cfg, dataDir), identityAllowed(cfg, dataDir)}
}

func (c *console) Settings() []ui.Setting {
	var out []ui.Setting
	for _, s := range c.current().Settings() {
		g := "General"
		if i := strings.Index(s.Key, "."); i > 0 {
			g = settingGroups[s.Key[:i]]
		}
		out = append(out, ui.Setting{Key: s.Key, Value: s.Value, Source: s.Source, Variable: s.Variable, About: s.About, Group: g,
			Secret: config.IsSecret(s.Key), FromEnv: strings.HasPrefix(s.Source, "env "), NeedsRestart: !liveSetting(s.Key)})
	}
	return out
}

func (c *console) settingsFile() string {
	if c.cfgFile != "" {
		return c.cfgFile
	}
	return config.DefaultFile
}

func (c *console) SaveSettings(changes map[string]string, actor string) (ui.SaveResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur := c.current()
	before := map[string]ui.Setting{}
	for _, s := range c.Settings() {
		before[s.Key] = s
	}
	next := *cur
	plain, secret := map[string]string{}, map[string]string{}
	var saved []string
	for k, v := range changes {
		b, ok := before[k]
		if !ok || !config.Known(k) {
			return ui.SaveResult{}, fmt.Errorf("unknown setting %q", k)
		}
		// A browser sends the line breaks of a text box as CRLF; the saved
		// value (and so the comparison with it) uses plain ones.
		v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
		if !b.Secret && v == b.Value {
			continue
		}
		if b.FromEnv {
			return ui.SaveResult{}, fmt.Errorf("%s is set by the environment variable %s where the engine was started; change it there", k, b.Variable)
		}
		if err := next.Set(k, v); err != nil {
			return ui.SaveResult{}, err
		}
		if b.Secret {
			secret[config.KeyEnv(k)] = v
		} else {
			plain[k] = v
		}
		saved = append(saved, k)
	}
	if len(saved) == 0 {
		return ui.SaveResult{File: c.settingsFile()}, nil
	}
	if err := next.Check(); err != nil {
		return ui.SaveResult{}, fmt.Errorf("not saved: %v", err)
	}
	res := ui.SaveResult{File: c.settingsFile()}
	for _, k := range saved {
		res.Restart = res.Restart || !liveSetting(k)
	}
	sort.Strings(saved)
	apply := func() error {
		if len(plain) > 0 {
			if err := config.SaveFile(res.File, plain); err != nil {
				return err
			}
		}
		if len(secret) > 0 {
			res.EnvFile = firstNonEmpty(config.DotEnvPath(), config.DotEnvFile)
			if err := config.SaveDotEnv(res.EnvFile, secret); err != nil {
				return err
			}
			for k, v := range secret {
				if config.Source(k) == config.DotEnvFile || os.Getenv(k) == "" {
					os.Setenv(k, v)
				}
			}
		}
		res.Saved = saved
		var es []events.Event
		for _, k := range saved {
			old, nv := before[k].Value, changes[k]
			if before[k].Secret {
				old, nv = "(secret)", "(secret changed)"
			}
			es = append(es, events.Event{Kind: events.KindSetting, Source: "ui", Actor: actor, Detail: k, Data: map[string]any{"from": old, "to": nv}})
		}
		if c.evlog != nil {
			_ = c.evlog.Add(es...)
		}
		return nil
	}
	// A save that turns sharing on or off (cloud.enabled or a channel) drops
	// everything recorded until then, this save included, before any upload
	// can see the new settings: nothing from while sharing was off is sent.
	var err error
	if c.signals != nil && sharingState(cur, c.dataDir) != sharingState(&next, c.dataDir) {
		err = c.signals.Switch(apply)
	} else {
		err = apply()
	}
	if err != nil {
		return ui.SaveResult{}, err
	}
	return res, nil
}

// --- rules ---

type ruleFile struct {
	origin string
	dir    string
	check  *rules.Check
}

// localRules reads the custom and proposed rule folders.
func (c *console) localRules() []ruleFile {
	var out []ruleFile
	for origin, root := range map[string]string{"custom": c.customDir(), "proposed": c.proposedDir()} {
		ents, _ := os.ReadDir(root)
		for _, e := range ents {
			dir := filepath.Join(root, e.Name())
			set, err := rules.LoadPaths(filepath.Join(dir, "check.yaml"))
			if err != nil {
				continue
			}
			for _, ch := range set.Sorted() {
				out = append(out, ruleFile{origin: origin, dir: dir, check: ch})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].check.ID < out[j].check.ID })
	return out
}

// reloadCustom gives the running engine the user's rules.
func (c *console) reloadCustom() {
	var cs []*rules.Check
	for _, r := range c.localRules() {
		cs = append(cs, r.check)
	}
	c.live.setCustom(cs)
}

// ruleCounts is each rule's track record: every finding it has on the books
// (accepted and rejected ones included, so reacting to a finding never makes
// its rule look quieter) and the latest reaction to each finding.
func (c *console) ruleCounts() (shown, accepted, rejected map[string]int) {
	shown, accepted, rejected = map[string]int{}, map[string]int{}, map[string]int{}
	if items, err := c.recs.List(context.Background(), book.Filter{View: "all-with-rejected"}); err == nil {
		for _, it := range items {
			shown[it.CheckID]++
		}
	}
	if m, err := c.store.LatestReactions(); err == nil {
		for _, r := range m {
			switch r.Reaction {
			case graph.ReactionAccepted:
				accepted[r.CheckID]++
			case graph.ReactionRejected:
				rejected[r.CheckID]++
			}
		}
	}
	return
}

func row(ch *rules.Check, origin string, shown, acc, rej map[string]int) ui.RuleRow {
	var langs []string
	if ch.Tier != rules.TierPro {
		langs = append(langs, ch.Scope.Languages...)
	}
	return ui.RuleRow{Languages: langs, ID: ch.ID, Name: ch.Name, Category: ch.Category, Kind: string(ch.Kind), Status: string(ch.Status), Tier: string(ch.Tier),
		Origin: origin, Pro: ch.Tier == rules.TierPro, Implemented: ch.Implemented(), Analyzer: analyzerOf(ch), Version: ch.Version, Shown: shown[ch.ID], Accepted: acc[ch.ID], Rejected: rej[ch.ID]}
}

// analyzerOf is the rule's detector kind ("cel" or "go:<name>"), or "".
func analyzerOf(ch *rules.Check) string {
	if ch.Detect == nil {
		return ""
	}
	return ch.Detect.Analyzer
}

func (c *console) Rules() []ui.RuleRow {
	shown, acc, rej := c.ruleCounts()
	names := c.categoryNames()
	var out []ui.RuleRow
	if src := c.live.p.Load(); src != nil {
		for _, ch := range src.checks {
			out = append(out, row(ch, "shipped", shown, acc, rej))
		}
	}
	for _, ch := range c.live.proChecks() {
		out = append(out, row(ch, "pro", shown, acc, rej))
	}
	for _, r := range c.localRules() {
		out = append(out, row(r.check, r.origin, shown, acc, rej))
	}
	for i := range out {
		out[i].CategoryName = names[out[i].Category]
	}
	return out
}

// categoryNames maps category ids (01, R02, E18, A21) to their names.
func (c *console) categoryNames() map[string]string {
	m := map[string]string{}
	if src := c.live.p.Load(); src != nil {
		for _, cat := range src.categories {
			m[cat.ID] = cat.Name
		}
	}
	return m
}

func (c *console) find(id string) (*rules.Check, *ruleFile) {
	for _, r := range c.localRules() {
		if r.check.ID == id {
			r := r
			return r.check, &r
		}
	}
	if src := c.live.p.Load(); src != nil {
		for _, ch := range src.checks {
			if ch.ID == id {
				return ch, nil
			}
		}
	}
	for _, ch := range c.live.proChecks() {
		if ch.ID == id {
			return ch, nil
		}
	}
	return nil, nil
}

func checkYAML(ch *rules.Check) string {
	b, _ := yaml.Marshal(map[string]any{"checks": []*rules.Check{ch}})
	return string(b)
}

// provenance says where a rule in use comes from, for the rule page.
func (c *console) provenance(ch *rules.Check, origin string) string {
	ver := ""
	if c.live != nil {
		_, ver = c.live.Current()
	}
	switch {
	case ch.Tier == rules.TierPro:
		return brand.DisplayName + " Pro rules, signed by " + brand.DisplayName + " (rules " + ver + ")"
	case origin != "shipped" && ch.Overrides:
		return "your own rules folder (" + origin + "), replacing the shipped rule with the same id (overrides: true)"
	case origin != "shipped":
		return "your own rules folder (" + origin + ")"
	}
	return brand.DisplayName + " community rules, from the signed bundle in use (rules " + ver + ")"
}

func (c *console) Rule(id string) (*ui.RuleDetail, error) {
	ch, rf := c.find(id)
	if ch == nil {
		return nil, nil
	}
	shown, acc, rej := c.ruleCounts()
	origin := "shipped"
	if rf != nil {
		origin = rf.origin
	}
	d := &ui.RuleDetail{RuleRow: row(ch, origin, shown, acc, rej), Risk: ch.Risk, Prevents: ch.Prevents, Fix: ch.Remediation.Summary}
	if ch.Tier != rules.TierPro {
		d.Notes = ch.Notes
	}
	d.CategoryName = c.categoryNames()[ch.Category]
	d.Publisher, d.Defined = c.provenance(ch, origin), ch.Sources
	switch {
	case d.Pro:
		// Pro detection logic is never shown.
	case rf != nil:
		b, _ := os.ReadFile(filepath.Join(rf.dir, "check.yaml"))
		d.YAML, d.Editable = string(b), true
		d.Versions = versions(rf.dir)
		d.Examples = ruleExamples(rf.dir)
	default:
		d.YAML = checkYAML(ch)
	}
	return d, nil
}

func (c *console) CustomizeRule(id, actor string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, rf := c.find(id)
	switch {
	case ch == nil:
		return "", fmt.Errorf("no rule %s", id)
	case rf != nil:
		return id, nil
	case ch.Tier == rules.TierPro:
		return "", fmt.Errorf("%s is a Pro rule; its logic cannot be copied", id)
	}
	cp := *ch
	cp.ID = ch.ID + ".custom"
	cp.Status = rules.StatusShadow
	// A customer's own rule is never community (SaveRule refuses any other tier); since the open-source
	// release every catalogue rule is tier community, so the copy must not inherit it.
	cp.Tier = rules.TierUnassigned
	cp.Contributor = "local"
	cp.Version = 1
	cp.Notes = strings.TrimSpace("Customized from " + ch.ID + ". " + ch.Notes)
	dir := filepath.Join(c.customDir(), cp.ID)
	if _, err := os.Stat(dir); err == nil {
		return cp.ID, nil
	}
	if err := os.MkdirAll(filepath.Join(dir, "tests"), 0o755); err != nil {
		return "", err
	}
	if ch.Source != "" {
		_ = copyTree(filepath.Join(filepath.Dir(ch.Source), "tests"), filepath.Join(dir, "tests"))
	}
	if err := os.WriteFile(filepath.Join(dir, "check.yaml"), []byte(checkYAML(&cp)), 0o644); err != nil {
		return "", err
	}
	c.logRule(cp.ID, "customized from "+id, actor)
	c.reloadCustom()
	return cp.ID, nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
}

// testIn writes yaml as the rule's check.yaml in a scratch copy of its
// folder, then validates, runs its examples and runs it on the indexed code.
func (c *console) testIn(rf *ruleFile, src string) (*ui.RuleTest, *rules.Check, error) {
	tmp, err := os.MkdirTemp("", "rule-test-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	_ = copyTree(filepath.Join(rf.dir, "tests"), filepath.Join(tmp, "tests"))
	if err := os.WriteFile(filepath.Join(tmp, "check.yaml"), []byte(src), 0o644); err != nil {
		return nil, nil, err
	}
	t := &ui.RuleTest{OK: true}
	set, err := rules.LoadPaths(filepath.Join(tmp, "check.yaml"))
	if err != nil {
		return &ui.RuleTest{Errors: []string{err.Error()}}, nil, nil
	}
	checks := set.Sorted()
	if len(checks) != 1 {
		return &ui.RuleTest{Errors: []string{"check.yaml must hold exactly one check"}}, nil, nil
	}
	ch := checks[0]
	known := map[string]bool{}
	if all, _ := c.live.Current(); all != nil {
		for _, k := range all {
			known[k.ID] = true
		}
	}
	for _, p := range rules.Validate(set, c.eval) {
		// The rule is checked on its own, so a pairing with a shipped
		// runtime signal looks unknown here; it is not.
		if m := unknownRef.FindStringSubmatch(p.Msg); m != nil && known[m[1]] {
			continue
		}
		if p.Error {
			t.OK = false
			t.Errors = append(t.Errors, p.String())
		}
	}
	if !t.OK {
		return t, ch, nil
	}
	if !hasFiles(filepath.Join(tmp, "tests")) {
		t.NoExamples, t.OK = true, false
	} else if ch.Implemented() {
		res, err := ruletest.Run(context.Background(), c.eval, tmp)
		if err != nil {
			t.OK = false
			t.Errors = append(t.Errors, err.Error())
		}
		for _, r := range res {
			t.Examples = append(t.Examples, strings.Replace(r.String(), tmp+string(os.PathSeparator), "", 1))
			if !r.OK() {
				t.OK = false
			}
		}
	}
	if ch.Implemented() && ch.Kind == rules.KindPreMerge {
		run := *ch
		run.Status = rules.StatusActive
		for _, e := range c.code.Latest() {
			res, err := premerge.Evaluate(context.Background(), c.eval, []*rules.Check{&run}, e.Index, premerge.Options{})
			if err != nil {
				continue
			}
			for _, f := range res.Findings {
				if len(t.Matches) < 50 {
					t.Matches = append(t.Matches, fmt.Sprintf("%s %s:%d", e.Repo, f.Location.File, f.Location.StartLine))
				}
			}
		}
	}
	return t, ch, nil
}

var unknownRef = regexp.MustCompile(`references unknown check "([^"]+)"`)

func hasFiles(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func (c *console) editable(id string) (*ruleFile, error) {
	_, rf := c.find(id)
	if rf == nil {
		return nil, fmt.Errorf("%s is not one of your rules; customize it first", id)
	}
	return rf, nil
}

func (c *console) TestRule(id, src string) (*ui.RuleTest, error) {
	rf, err := c.editable(id)
	if err != nil {
		return nil, err
	}
	t, _, err := c.testIn(rf, src)
	return t, err
}

type versionMeta struct {
	Version int       `yaml:"version"`
	At      time.Time `yaml:"at"`
	Actor   string    `yaml:"actor"`
}

func versions(dir string) []ui.RuleVersion {
	b, err := os.ReadFile(filepath.Join(dir, "versions", "history.yaml"))
	if err != nil {
		return nil
	}
	var vs []versionMeta
	_ = yaml.Unmarshal(b, &vs)
	var out []ui.RuleVersion
	for i := len(vs) - 1; i >= 0; i-- {
		out = append(out, ui.RuleVersion{Version: vs[i].Version, At: vs[i].At, Actor: vs[i].Actor})
	}
	return out
}

// keepVersion saves the rule's current check.yaml as the next version.
func keepVersion(dir, actor string) error {
	cur, err := os.ReadFile(filepath.Join(dir, "check.yaml"))
	if err != nil {
		return err
	}
	vdir := filepath.Join(dir, "versions")
	if err := os.MkdirAll(vdir, 0o755); err != nil {
		return err
	}
	var vs []versionMeta
	if b, err := os.ReadFile(filepath.Join(vdir, "history.yaml")); err == nil {
		_ = yaml.Unmarshal(b, &vs)
	}
	n := len(vs) + 1
	if err := os.WriteFile(filepath.Join(vdir, fmt.Sprintf("v%d.yaml", n)), cur, 0o644); err != nil {
		return err
	}
	vs = append(vs, versionMeta{Version: n, At: time.Now().UTC(), Actor: actor})
	b, _ := yaml.Marshal(vs)
	return os.WriteFile(filepath.Join(vdir, "history.yaml"), b, 0o644)
}

func (c *console) SaveRule(id, src, actor string) (*ui.RuleTest, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rf, err := c.editable(id)
	if err != nil {
		return nil, err
	}
	t, ch, err := c.testIn(rf, src)
	if err != nil {
		return nil, err
	}
	if ch == nil || len(t.Errors) > 0 {
		return t, fmt.Errorf("not saved: %s", strings.Join(t.Errors, "; "))
	}
	if ch.ID != id {
		return t, fmt.Errorf("not saved: the id must stay %s (create a new rule for a new id)", id)
	}
	if ch.Scored() && (!t.OK || t.NoExamples) {
		return t, fmt.Errorf("not saved: a rule must pass its examples before it is made active; keep status: shadow until it does")
	}
	if ch.Tier != rules.TierUnassigned && ch.Tier != "" {
		return t, fmt.Errorf("not saved: your rules keep tier: unassigned")
	}
	if err := keepVersion(rf.dir, actor); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(rf.dir, "check.yaml"), []byte(src), 0o644); err != nil {
		return nil, err
	}
	c.logRule(id, "saved ("+string(ch.Status)+")", actor)
	c.reloadCustom()
	return t, nil
}

func (c *console) RollbackRule(id string, version int, actor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	rf, err := c.editable(id)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(rf.dir, "versions", fmt.Sprintf("v%d.yaml", version)))
	if err != nil {
		return fmt.Errorf("no version %d of %s", version, id)
	}
	if err := keepVersion(rf.dir, actor); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(rf.dir, "check.yaml"), b, 0o644); err != nil {
		return err
	}
	c.logRule(id, fmt.Sprintf("rolled back to version %d", version), actor)
	c.reloadCustom()
	return nil
}

func (c *console) logRule(id, what, actor string) {
	if c.evlog != nil {
		_ = c.evlog.Add(events.Event{Kind: events.KindRuleChange, Source: "ui", Actor: actor, CheckID: id, Category: categoryOf(id), Label: "custom rule", Detail: what})
	}
}

// --- indexes and health ---

func (c *console) Indexes() ui.IndexesView {
	cs := c.code.Summary()
	v := ui.IndexesView{Dir: cs.Dir}
	for _, ix := range cs.Indexes {
		age := "—"
		if !ix.Loaded.IsZero() {
			age = time.Since(ix.Loaded).Round(time.Minute).String()
		}
		row := ui.IndexRow{Repo: ix.Repo, Commit: ix.Commit, Version: ix.Version, Services: strings.Join(ix.Services, ", "),
			Files: ix.Files, Path: firstNonEmpty(ix.Path, ix.File), Age: age, Size: humanBytes(ix.Bytes),
			Languages: strings.Join(ix.Languages, ", "), Lines: ix.Lines, Sites: ix.Sites, Kinds: kindCounts(ix.ByKind)}
		for _, f := range ix.Contents {
			row.Contents = append(row.Contents, ui.IndexFileRow{Path: f.Path, Language: f.Language, Lines: f.Lines,
				Sites: f.Sites, Kinds: kindCounts(f.ByKind), ParseErrors: f.ParseErrors})
		}
		v.Indexes = append(v.Indexes, row)
	}
	for f, e := range cs.Errors {
		v.Errors = append(v.Errors, f+": "+e)
	}
	if c.puller != nil {
		last := c.puller.Last()
		v.Store = last.Store
		if !last.At.IsZero() {
			v.LastPull = last.At.Local().Format("2006-01-02 15:04")
			if last.Error != "" {
				v.LastPull += " (failed: " + last.Error + ")"
			}
		}
	}
	return v
}

// agentControl is the agent's schedule and today's budget, as now.
func (c *console) agentControl() agentControl {
	var open bool
	var next time.Time
	if c.recs != nil {
		open, next = c.recs.AgentWindow()
	}
	return agentControlOf(c.current(), c.dataDir, open, next)
}

func (c *console) Health() []ui.HealthCheck {
	var out []ui.HealthCheck
	add := func(name string, ok bool, warn bool, detail, fix string) {
		st := "ok"
		if !ok {
			st = "bad"
			if warn {
				st = "warn"
			}
		}
		out = append(out, ui.HealthCheck{Name: name, Status: st, Detail: detail, Fix: fix})
	}
	st := c.view.Status()
	add("Rules loaded", st.RulesVersion != "" && st.RulesVersion != "none", false, "rules "+st.RulesVersion,
		"install a bundle (Rules → Bundles and upload) or start with --rules")
	add("Code indexes", st.Indexes > 0 && st.IndexErrors == 0, st.Indexes > 0, fmt.Sprintf("%d loaded, %d unreadable", st.Indexes, st.IndexErrors),
		"build one in CI with `"+brand.BinaryName+" index` and put it in the index folder or your bucket (docs/code-indexes.md)")
	add("Telemetry arriving", st.Received > 0, true, firstNonEmpty(st.LastReceived, "nothing received yet"),
		"point your OpenTelemetry Collector at this engine's OTLP ports with the safe exporter settings (docs/runtime.md)")
	add("Load", st.Dropped-st.DroppedPaused == 0, true, fmt.Sprintf("mode %s, %d dropped", st.Mode, st.Dropped-st.DroppedPaused),
		"drops under load are expected and never slow the collector; see the capacity guide if they persist")
	add("Code index delivery", c.puller != nil, true, map[bool]string{true: "pulling from your bucket", false: "reading the index folder only"}[c.puller != nil],
		"optional: set --index-source or "+brand.Env("INDEX_STORE")+" to pull indexes from your bucket")
	cfg := c.current()
	gh := ghapp.OpenStore(c.dataDir).App()
	if gh != nil {
		kind := map[bool]string{true: "personal account", false: "organisation"}[gh.PersonalOwner()]
		add("GitHub", true, false, "connected to "+gh.Owner+" ("+kind+") with app "+gh.Slug, "")
	} else {
		add("GitHub", false, true, "not connected: no sign-in with GitHub, private branch scans or fix pull requests",
			"Connect → Sign in with GitHub, and choose an organisation or your personal account")
	}
	agent := finding.Agent()
	switch m := cfg.ModelsConfig(); {
	case !cfg.LLM.Enabled:
		add(agent, true, false, "off: nothing is sent to any model", "")
	case cfg.LLM.Key() == "" && models.NeedsKey(m.Provider):
		add(agent, false, false, "on, but there is no API key for "+m.Provider, "Settings → "+agent+": add the "+m.Provider+" key, save, and restart")
	case m.Provider == models.Tomosu && models.TomosuReady() != nil:
		add(agent, false, false, "on, with the Tomosu free account, but nobody is signed in to Tomosu cloud", "Profile → sign up or sign in to Tomosu cloud (or choose another provider in Settings)")
	case models.ModelMismatch(m.Provider, m.Model) != "":
		add(agent, false, false, models.ModelMismatch(m.Provider, m.Model), "Settings → "+agent+": choose a "+m.Provider+" model")
	default:
		add(agent, true, false, "on: "+m.Name(), "")
	}
	if cfg.LLM.Enabled {
		ok, detail, fix := runtimeAgentReadiness(cfg, c.code, c.recs)
		add("Runtime fixes from "+agent, ok, true, detail, fix)
		ac := c.agentControl()
		add(agent+" schedule and budget", !ac.Budget.Exhausted, true, ac.Summary,
			"wait for the new day, or raise llm.max_daily_calls in Settings → "+agent+" (0 = no cap)")
	}
	if cfg.Run.IngestPaused() {
		add("Taking in OpenTelemetry data", false, true, fmt.Sprintf("paused (run.ingest): %d item(s) dropped since the engine started", st.DroppedPaused),
			"Settings → OpenTelemetry: set run.ingest to on, or run `"+brand.BinaryName+" ingest resume`")
	}
	if prs, err := fixpr.OpenStore(c.dataDir).List(); err == nil && len(prs) > 0 {
		open, merged := 0, 0
		for _, p := range fixpr.ByPull(prs) {
			switch p.State {
			case fixpr.StateOpen:
				open++
			case fixpr.StateMerged:
				merged++
			}
		}
		add("Fix pull requests", true, false, fmt.Sprintf("%d open, %d merged (one per repository and branch)", open, merged), "")
	} else if gh != nil {
		add("Fix pull requests", true, false, "none yet: Accept a finding with a fix while signed in with GitHub", "")
	}
	switch fs := fixsafety.OpenStore(c.dataDir).Status(); fs.Entitled {
	case fixsafety.EntitledYes:
		detail := fmt.Sprintf("on: watching production after each fix is deployed; %d verdict(s)", fs.Verdicts)
		add("Fix safety", fs.LastErr == "", true, firstNonEmpty(fs.LastErr, detail), "check the Tomosu cloud connection on Profile")
	case fixsafety.EntitledNo:
		add("Fix safety", true, false, "not in this account's plan: production after a fix's deploy is not watched", "")
	case fixsafety.EntitledOff:
		add("Fix safety", true, false, "off (cloud.channels.outcomes)", "")
	}
	if scans := ghscan.OpenStore(c.dataDir).List(); len(scans) > 0 {
		last := scans[0].At
		for _, sc := range scans {
			if sc.At.After(last) {
				last = sc.At
			}
		}
		add("Pre-Merge scans", true, false, fmt.Sprintf("%d branch scan(s) kept, last %s", len(scans), last.Local().Format("2006-01-02 15:04")), "")
	} else {
		add("Pre-Merge scans", true, true, "no branch scanned yet", "Pre-Merge: scan a public repository, or your own after connecting GitHub")
	}
	custom, proposed := 0, 0
	for _, r := range c.localRules() {
		if r.origin == "proposed" {
			proposed++
		} else {
			custom++
		}
	}
	add("Your rules", true, false, fmt.Sprintf("%d custom, %d proposed from accepted %s findings (all start in shadow)", custom, proposed, agent), "")
	keys := accesskeys.Open(c.dataDir).List()
	add("Sign-in", gh != nil || len(keys) > 0 || c.tokenSet, true,
		fmt.Sprintf("GitHub %s · %d access key(s) · start-up key %s", map[bool]string{true: "connected", false: "not connected"}[gh != nil], len(keys),
			map[bool]string{true: "fixed", false: "one-time (printed at start-up)"}[c.tokenSet]),
		"connect GitHub so people sign in as themselves, or create an access key in Settings → Access keys")
	if c.pro != nil {
		name, detail, fix, ok, warn := proHealth(c.pro.Status(), time.Now())
		if name != "" {
			add(name, ok, warn, detail, fix)
		}
	}
	add("Contributions", true, false, "proposed as pull requests to "+cfg.ContribGitHubRepo()+" from the contributor's own GitHub account, or saved as files", "")
	add("Operations log", c.evlog != nil, true, map[bool]string{true: "recording (dashboard on)", false: "unavailable: the data folder is not writable"}[c.evlog != nil],
		"make the data folder writable by the engine")
	for _, h := range []struct{ name, host, repo string }{{"GitHub", "github", cfg.Integrations.GitHub.Repo}, {"GitLab", "gitlab", cfg.Integrations.GitLab.Repo}, {"Bitbucket", "bitbucket", cfg.Integrations.Bitbucket.Repo}} {
		if h.repo != "" {
			add(h.name+" integration", hostToken(cfg, h.host) != "", true, h.repo, "set "+config.KeyEnv("integrations."+h.host+".token")+" in Settings")
		}
	}
	return out
}

// proHealth is the Pro rules line of the setup checks (and `health`): whether they are in use, which version, until when,
// and the exact fix when the sign-in or license key does not work. Nothing at all for an install with neither.
func proHealth(st prorules.Status, now time.Time) (name, detail, fix string, ok, warn bool) {
	name = "Pro rules"
	if !st.Entitled && !st.Active {
		if st.LastError != "" {
			return name, "not in use: " + st.LastError, "sign in to " + brand.DisplayName + " cloud with a Pro plan, or set " + config.KeyEnv("cloud.license_key"), false, true
		}
		return "", "", "", true, false
	}
	via := map[bool]string{true: " with the license key", false: " with the sign-in"}[st.Source == cloudclient.ProSourceLicense]
	if st.Active {
		detail = fmt.Sprintf("%d in use%s, version %s, expires %s", st.Checks, via, st.Version, st.ExpiresAt.Local().Format("2006-01-02"))
		if st.Prompts > 0 {
			detail += fmt.Sprintf(", %d Pro prompt(s)", st.Prompts)
		}
		left := st.ExpiresAt.Sub(now)
		if st.LastError != "" {
			detail += "; last update failed: " + st.LastError
			return name, detail, proFix(st.LastError), left > 3*24*time.Hour, true
		}
		return name, detail, "", true, false
	}
	if st.LastError == "" {
		return name, "fetching" + via + "…", "", true, true
	}
	return name, "not in use: " + st.LastError, proFix(st.LastError), false, false
}

// proFix turns a Pro rules error into the step that fixes it.
func proFix(msg string) string {
	switch {
	case strings.Contains(msg, "license key (cloud.license_key) is not valid"):
		return "create a new license key in " + brand.DisplayName + " cloud and set " + config.KeyEnv("cloud.license_key") + " to it"
	case strings.Contains(msg, "maximum"):
		return "remove an engine you no longer use from the license key in " + brand.DisplayName + " cloud, or ask for a higher limit"
	case strings.Contains(msg, "no Pro plan"):
		return "sign in with an account that has a Pro plan"
	case strings.Contains(msg, "expired"):
		return "let the engine reach " + brand.DisplayName + " cloud (check cloud.url and the proxy), then press Update now on Pro Rules"
	}
	return "check that the engine can reach " + brand.DisplayName + " cloud (cloud.url, proxy), then press Update now on Pro Rules"
}

func hostToken(cfg *config.Config, host string) string {
	switch host {
	case "github":
		return firstNonEmpty(cfg.Integrations.GitHub.Token, os.Getenv("GITHUB_TOKEN"))
	case "gitlab":
		return firstNonEmpty(cfg.Integrations.GitLab.Token, os.Getenv("GITLAB_TOKEN"))
	case "bitbucket":
		return firstNonEmpty(cfg.Integrations.Bitbucket.Token, os.Getenv("BITBUCKET_TOKEN"))
	}
	return ""
}

// github wires sign-in with the customer's own GitHub App into the console.
// Hosts and admins are read fresh so a settings change applies at once.
func (c *console) github() *ui.GitHub {
	return &ui.GitHub{
		Store:  ghapp.OpenStore(c.dataDir),
		Hosts:  func() ghapp.Hosts { return githubHosts(c.current()) },
		Admins: func() []string { return c.current().Run.Admins },
		OnEvent: func(kind, actor, detail string) {
			if c.evlog != nil {
				_ = c.evlog.Add(events.Event{Kind: events.KindAccess, Label: kind, Source: "ui", Actor: actor, Detail: detail})
			}
		},
		OnSignIn: func(u ghapp.User) {
			if identityAllowed(c.current(), c.dataDir) {
				signals.OpenStore(c.dataDir).SignedIn(signals.Person{Login: u.Login, GitHubID: u.ID, Name: u.Name, Host: "github"})
			}
		},
	}
}

// kindCounts orders site kinds by how many there are, so the biggest part
// of an index is the first thing read.
func kindCounts(m map[string]int) []ui.KindCount {
	out := make([]ui.KindCount, 0, len(m))
	for k, n := range m {
		out = append(out, ui.KindCount{Kind: k, N: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}

// humanBytes is a size a person can read at a glance.
func humanBytes(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.0f kB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

// ruleExamples reads a local rule's test examples.
func ruleExamples(dir string) []ui.RuleExample {
	var out []ui.RuleExample
	for _, k := range []struct{ sub, kind string }{{"positive", "flags"}, {"negative", "passes"}} {
		es, _ := os.ReadDir(filepath.Join(dir, "tests", k.sub))
		for _, e := range es {
			if e.IsDir() {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, "tests", k.sub, e.Name()))
			if err != nil || len(b) > 64<<10 {
				continue
			}
			out = append(out, ui.RuleExample{Kind: k.kind, File: e.Name(), Code: string(b)})
		}
	}
	return out
}

// agentPatterns are the patterns in the agent's memory with people's
// reactions to them.
func (c *console) agentPatterns() []agentmem.Pattern {
	cfg := c.current()
	es, _ := agentmem.Open(c.dataDir, cfg.LLM.MemoryDays).Load()
	// Reactions from the console (the engine's store) and from the
	// terminal (table cli_reactions), as `rules propose` reads them.
	rs := asAgentReactions(terminalReactions(c.dataDir))
	if m, err := c.store.LatestReactions(); err == nil {
		for _, r := range m {
			rs = append(rs, agentmem.Reaction{FindingID: r.FindingID, CheckID: r.CheckID, Reaction: r.Reaction, Reason: r.Reason, At: r.At})
		}
	}
	return agentmem.NewIndex(es).Patterns(rs)
}

var ruleStatusRe = regexp.MustCompile(`(?m)^\s*status:\s*([a-z-]+)`)

// AgentPatterns lists accepted agent findings by pattern, with the rule
// proposed from each, if any.
func (c *console) AgentPatterns() []ui.PatternRow {
	names := c.categoryNames()
	var out []ui.PatternRow
	for _, p := range c.agentPatterns() {
		if p.Accepted == 0 {
			continue
		}
		row := ui.PatternRow{Key: p.Key, Category: p.Category, CategoryName: names[p.Category], Title: p.Title,
			Accepted: p.Accepted, Rejected: p.Rejected, Count: p.Count, Repos: p.Repos, FindingIDs: p.Findings}
		id := p.Category + ".proposed-" + slug(p.Title)
		if b, err := os.ReadFile(filepath.Join(c.proposedDir(), id, "check.yaml")); err == nil {
			row.RuleID = id
			if m := ruleStatusRe.FindSubmatch(b); m != nil {
				row.RuleStatus = string(m[1])
			}
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Accepted > out[j].Accepted })
	return out
}

// ProposeRule writes a rule from one accepted pattern into proposed-rules:
// its flagged code as positive examples, checked fixes as negative ones,
// and (with model assist on) a condition the engine tests. A rule whose
// tests pass is saved in shadow, otherwise as a candidate; neither is shown
// to anyone until a person makes it active.
func (c *console) ProposeRule(key, actor string) (string, string, error) {
	var pat *agentmem.Pattern
	for _, p := range c.agentPatterns() {
		if p.Key == key {
			p := p
			pat = &p
			break
		}
	}
	if pat == nil {
		return "", "", fmt.Errorf("no accepted pattern %q (it may have aged out of the agent's memory)", key)
	}
	var mc *models.Config
	if cfg := c.current(); cfg != nil && cfg.LLM.Enabled {
		m := cfg.ModelsConfig()
		mc = &m
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := proposeOne(ctx, c.eval, mc, *pat, c.proposedDir(), 3)
	if err != nil {
		return "", "", err
	}
	if c.evlog != nil {
		_ = c.evlog.Add(events.Event{Kind: events.KindRuleChange, Source: "ui", Actor: actor, CheckID: res.ID, Category: pat.Category, Label: "proposed rule", Detail: "proposed from accepted agent findings (" + res.Status + ")"})
	}
	c.reloadCustom()
	return res.ID, res.Status, nil
}

// CorrectRule copies the rule behind a rejected finding into the user's
// rules (or uses the copy already there) and adds the rejected code as a
// negative example. With Tomosu Agent on, the agent then rewrites the
// copy's condition so it still flags the rule's positive examples but not
// the rejected code, and the engine tests it (up to three attempts). note
// says what happened.
func (c *console) CorrectRule(findingID, actor string) (string, string, error) {
	it, err := c.recs.Get(context.Background(), findingID)
	if err != nil || it == nil {
		return "", "", fmt.Errorf("no finding %s", findingID)
	}
	if it.AISuggested() {
		return "", "", fmt.Errorf("this is a %s: no existing rule matched, so there is no rule to correct", finding.RouteName[finding.RouteModelFound])
	}
	id, err := c.CustomizeRule(it.CheckID, actor)
	if err != nil {
		return "", "", err
	}
	code := c.codeAround(it.Location.Repo, it.Location.File, it.Location.StartLine)
	ext := filepath.Ext(it.Location.File)
	if ext != ".py" {
		code = strings.Replace(code, "# ", "// ", 2)
	}
	ch, rf := c.find(id)
	if ch == nil || rf == nil {
		return "", "", fmt.Errorf("the copy %s could not be read", id)
	}
	dir := filepath.Join(rf.dir, "tests", "negative")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	name := "rejected-" + slug(findingID) + ext
	if err := os.WriteFile(filepath.Join(dir, name), []byte(code), 0o644); err != nil {
		return "", "", err
	}
	c.logRule(id, "negative example from rejected finding "+findingID, actor)
	note := "Your copy has the rejected code as an example it must not flag. Change its condition below and test it."
	cfg := c.current()
	if cfg != nil && cfg.LLM.Enabled {
		note = c.agentCorrect(ch, rf.dir, actor)
	}
	c.reloadCustom()
	return id, note, nil
}

// agentCorrect asks Tomosu Agent for a condition that passes every example
// of the rule (the rejected code now among the negatives) and keeps the
// first one that does; otherwise the rule is left as it was.
func (c *console) agentCorrect(ch *rules.Check, dir, actor string) string {
	if ch.Detect == nil || ch.Detect.Analyzer != "cel" {
		return "This rule's detection is not a condition " + finding.Agent() + " can rewrite; edit it below."
	}
	if fails := testProposal(context.Background(), c.eval, dir); len(fails) == 0 {
		return "Your copy already passes the rejected example; nothing to change."
	}
	examples := func(sub string, marked bool) []string {
		var out []string
		es, _ := os.ReadDir(filepath.Join(dir, "tests", sub))
		for _, e := range es {
			b, err := os.ReadFile(filepath.Join(dir, "tests", sub, e.Name()))
			if err != nil || e.IsDir() {
				continue
			}
			lang := "python"
			if ext := filepath.Ext(e.Name()); ext != ".py" {
				lang = map[string]string{".js": "javascript", ".ts": "javascript", ".go": "go", ".rs": "rust"}[ext]
			}
			if lang != "" {
				out = append(out, siteFacts(lang, e.Name(), string(b), marked)...)
			}
		}
		return out
	}
	in := models.ProposeInput{Category: ch.Category, Title: ch.Name, Risk: ch.Risk, Positive: examples("positive", true), Negative: examples("negative", false),
		Previous: ch.Detect.Target + ": " + ch.Detect.Condition, Feedback: "it flags a negative example people rejected as a false positive; keep flagging every positive example"}
	mc := c.current().ModelsConfig()
	orig := *ch.Detect
	write := func(d rules.Detect) error {
		cp := *ch
		cp.Detect = &d
		return os.WriteFile(filepath.Join(dir, "check.yaml"), []byte(checkYAML(&cp)), 0o644)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	last := ""
	for attempt := 1; attempt <= 3; attempt++ {
		prop, err := models.ProposeRule(ctx, mc, in, nil)
		if err != nil {
			last = err.Error()
			break
		}
		if err := write(rules.Detect{Analyzer: "cel", Target: prop.Target, Condition: prop.Condition}); err != nil {
			return "The rule could not be saved: " + err.Error()
		}
		fails := testProposal(ctx, c.eval, dir)
		if len(fails) == 0 {
			c.logRule(ch.ID, "condition corrected by "+finding.Agent(), actor)
			return fmt.Sprintf("%s corrected the condition (attempt %d): it now passes all its examples, including the rejected code. It is in shadow; make it active, or contribute it.", finding.Agent(), attempt)
		}
		last = strings.Join(fails, "; ")
		in.Previous, in.Feedback = prop.Target+": "+prop.Condition, last
	}
	_ = write(orig)
	return finding.Agent() + " could not find a condition that passes every example (" + truncate(last, 200) + "). The rejected code is in place as an example; edit the condition below."
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
