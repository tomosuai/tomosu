// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package signals builds the learning signals the engine sends to Tomosu
// cloud, with no sign-in: how rules and fixes fare, what Tomosu Agent did,
// how the product is used and set up, and what each person did under a
// look-alike name. With identity on, the Identity section (details.go) also
// names the people, their organizations and public repositories.
// They make the rules matrix more precise for community and Pro users.
//
// Everything here is built from what the engine already records locally
// (its operations log, fix pull requests, setup checks, page use), and only
// through typed fields: a payload can hold rule ids from the catalogue,
// fixed words (reasons, sources, routes, setting names, page names), numbers
// and look-alike names. Outside the Identity section it can never hold code,
// file paths, real repository, service or function names, people's names or
// e-mail addresses, raw logs or secrets; a test fails if one ever appears.
//
// The payload travels like PRI measurements: JSON over HTTPS to Tomosu
// cloud, or as a file through the outbox for an engine with no connection.
// `signals show` prints exactly what the next upload holds.
package signals

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudlink"
	"github.com/tomosuai/tomosu/engine/events"
)

// PayloadVersion is the version of the payload's shape.
// Version 2 adds
// lifecycle, surfaces, people, integrations, funnels, performance, errors,
// teasers, impact counts and repository context; every v1 field stays.
const PayloadVersion = 2

// Payload is one upload.
type Payload struct {
	PayloadVersion int    `json:"payload_version"`
	InstallID      string `json:"install_id"`
	// EngineID names the engine on that computer: a one-way hash of the system key and the folder it was started from.
	EngineID      string `json:"engine_id,omitempty"`
	EngineVersion string `json:"engine_version,omitempty"`
	RulesVersion  string `json:"rules_version,omitempty"`
	// Since and Until bound the period the payload covers.
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`

	Context       Context            `json:"context"`
	Targets       []Target           `json:"targets,omitempty"`
	Rules         []RuleStat         `json:"rules,omitempty"`
	Fixes         FixStats           `json:"fixes"`
	Agent         AgentStats         `json:"agent"`
	Scans         ScanStats          `json:"scans"`
	Runtime       map[string]int     `json:"runtime_signals,omitempty"`
	Contributions map[string]int     `json:"contributions,omitempty"`
	Usage         map[string]int     `json:"usage,omitempty"`
	Setup         []SetupCheck       `json:"setup,omitempty"`
	Settings      map[string]int     `json:"settings_changed,omitempty"`
	Access        int                `json:"access_changes,omitempty"`
	Impact        map[string]float64 `json:"impact,omitempty"`

	// Version 2 groups (see v2.go): counts, buckets, day-precision dates and
	// words from closed lists only.
	ImpactCounts map[string]int            `json:"impact_counts,omitempty"`
	Lifecycle    *Lifecycle                `json:"lifecycle,omitempty"`
	Surfaces     Surfaces                  `json:"surfaces"`
	People       People                    `json:"people"`
	Integrations *Integrations             `json:"integrations,omitempty"`
	Funnels      Funnels                   `json:"funnels"`
	Performance  Performance               `json:"performance"`
	Errors       map[string]int            `json:"errors,omitempty"`
	Teasers      map[string]map[string]int `json:"teasers,omitempty"`

	// Detailed sections (see details.go). Everything that
	// names a person, an organization or a public repository is in Identity
	// only, and only while cloud.channels.identity is on; the rest refers to
	// repositories and people by look-alike names.
	ScanLog       []ScanRecord   `json:"scan_log,omitempty"`
	Findings      *FindingStats  `json:"findings,omitempty"`
	RuntimeStats  *RuntimeStats  `json:"runtime,omitempty"`
	RulesCatalog  *RulesStats    `json:"rules_catalog,omitempty"`
	Graph         *GraphStats    `json:"graph,omitempty"`
	ContribTarget map[string]int `json:"contributions_by_target,omitempty"`
	Identity      *Identity      `json:"identity,omitempty"`
	// PeopleActivity is what each person did, under their key (team.go).
	PeopleActivity []PersonActivity `json:"people_activity,omitempty"`
	// CloudLink is the engine's own count of its calls to Tomosu cloud since
	// the last accepted upload, per channel: attempts, outcomes and reasons
	// as codes from closed lists, times to the minute (package cloudlink).
	// Absent when there was no call.
	CloudLink *cloudlink.Report `json:"cloud_link,omitempty"`

	// Not sent: the Store counters this payload was built from (taken away
	// once it is confirmed) and the runtime totals behind the runtime
	// section's changes (the next baseline).
	UsageSnapshot map[string]int `json:"-"`
	RuntimeTotals *RuntimeStats  `json:"-"`
}

// Context is coarse facts about the install.
type Context struct {
	OS       string `json:"os,omitempty"`
	Arch     string `json:"arch,omitempty"`
	RunsIn   string `json:"runs_in,omitempty"` // host, docker, kubernetes, ci
	Repos    int    `json:"repositories"`
	Services int    `json:"services"`
	// Plan is community or pro.
	Plan string `json:"plan,omitempty"`
	// AgentProvider is the kind of model provider Tomosu Agent uses, when
	// it is on (a provider id from a closed list: openai, anthropic, tomosu,
	// deepseek, ollama…); never a key, model or endpoint.
	AgentProvider string `json:"agent_provider,omitempty"`
}

// Target is a repository or service under its look-alike name.
type Target struct {
	// Alias is the hidden key that tells repositories apart; Name is what a
	// repository is shown as: its public name, or "Private repo".
	Alias string `json:"alias"`
	Name  string `json:"name,omitempty"`
	Kind  string `json:"kind"` // repository, service
	// TeamKey is the repository's key shared by the team's computers and
	// PRIHandle the handle its PRI score carries.
	TeamKey   string `json:"team_key,omitempty"`
	PRIHandle string `json:"pri_handle,omitempty"`
	Scans     int    `json:"scans,omitempty"`
	Findings  int    `json:"open_findings"`
	Accepted  int    `json:"accepted,omitempty"`
	Rejected  int    `json:"rejected,omitempty"`
	Merged    int    `json:"fix_prs_merged,omitempty"`
	// Size is a bucket of how many findings the latest scan had.
	Size string `json:"size,omitempty"`
	// Language is the repository's main language and Frameworks the known
	// libraries it uses, both from closed lists (v2).
	Language   string   `json:"language,omitempty"`
	Frameworks []string `json:"frameworks,omitempty"`
}

// RuleStat is how one rule fared.
type RuleStat struct {
	CheckID string `json:"check_id"`
	// CheckVersion and Name are the catalogue's (custom rules have neither).
	CheckVersion int            `json:"check_version,omitempty"`
	Name         string         `json:"name,omitempty"`
	Category     string         `json:"category,omitempty"`
	Shown        int            `json:"shown"`
	Accepted     int            `json:"accepted"`
	Rejected     int            `json:"rejected"`
	Reasons      map[string]int `json:"reject_reasons,omitempty"`
	// ByAgent counts decisions made by an agent rather than a person.
	ByAgent int `json:"by_agent,omitempty"`
	// Routes say how its findings were produced (rule fix, agent draft...).
	Routes map[string]int `json:"routes,omitempty"`
	// FixSources count accepted fixes by where the fix came from.
	FixSources map[string]int `json:"fix_sources,omitempty"`
	// MedianHoursToFix is from a finding to its Accept.
	MedianHoursToFix float64 `json:"median_hours_to_fix,omitempty"`
	Merged           int     `json:"fix_prs_merged,omitempty"`
	Closed           int     `json:"fix_prs_closed,omitempty"`
	// Kept and Reverted are its merged fixes followed into later code;
	// Impact counts its accepted fixes by impact bucket.
	Kept     int            `json:"kept,omitempty"`
	Reverted int            `json:"reverted,omitempty"`
	Impact   map[string]int `json:"impact,omitempty"`
}

// FixStats are fix pull requests by what happened and where the fix came from.
type FixStats struct {
	Opened             map[string]int `json:"opened,omitempty"`
	Merged             map[string]int `json:"merged,omitempty"`
	Closed             map[string]int `json:"closed,omitempty"`
	MedianHoursToMerge float64        `json:"median_hours_to_merge,omitempty"`
	AutoMerge          int            `json:"auto_merge,omitempty"`
	Kept               int            `json:"kept,omitempty"`
	Reverted           int            `json:"reverted,omitempty"`
}

// AgentStats are what Tomosu Agent did.
type AgentStats struct {
	Runs   int            `json:"runs"`
	Counts map[string]int `json:"counts,omitempty"`
}

// ScanStats are scans and what they found, by catalogue category.
type ScanStats struct {
	Scans      int            `json:"scans"`
	Failed     int            `json:"failed,omitempty"`
	Findings   int            `json:"findings"`
	ByCategory map[string]int `json:"by_category,omitempty"`
	ByCheck    map[string]int `json:"by_check,omitempty"`
	ByRoute    map[string]int `json:"by_route,omitempty"`
	BySeverity map[string]int `json:"by_severity,omitempty"`
	ByLabel    map[string]int `json:"by_label,omitempty"`
	Kinds      map[string]int `json:"kinds,omitempty"` // cli, branch scan, ...
}

// SetupCheck is one setup check's state: its fixed name and ok, warn or bad.
type SetupCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Input is everything a payload is built from.
type Input struct {
	InstallID     string
	EngineID      string
	Salt          []byte
	EngineVersion string
	RulesVersion  string
	Since, Until  time.Time
	Events        []events.Event
	// Known says a rule id is in the catalogue; other ids (a customer's own
	// rules) are counted under "custom".
	Known   func(checkID string) bool
	Context Context
	Usage   map[string]int
	Setup   []SetupCheck
	// SettingNames are the setting keys that may be named (config keys).
	SettingNames map[string]bool
	// Kept and Reverted are fixes followed after merging (package outcome).
	Kept, Reverted int
	// Impact is the share of applied fixes by impact bucket. When nil, it is
	// worked out from the impact buckets recorded on Accept events.
	Impact map[string]float64

	// Version 2 inputs. Lifecycle is the install's milestones (kept by the
	// Store); Integrations is read from the running engine (nil from a
	// one-shot command); SignedIn says someone is signed in to Tomosu cloud.
	Lifecycle    *Lifecycle
	Integrations *Integrations

	// Public are the repositories known to be public (shown by name while
	// Identity is given); the events' public scans are added to it.
	Public map[string]bool

	// Detailed inputs (details.go). Identity is nil when
	// cloud.channels.identity is off; the others are nil in one-shot commands.
	Identity *Identity
	Findings []FindingFact
	Runtime  *RuntimeStats
	Rules    *RulesStats
	Graph    *GraphStats

	// TeamSalt is the team's secret from the Tomosu cloud account (nil when
	// never signed in); RuleInfo gives a catalogue rule's name and version;
	// KeptByCheck and RevertedByCheck are fixes followed after merging, per
	// rule; PersonHost is the code host of each known login (lowercase).
	TeamSalt        []byte
	RuleInfo        func(checkID string) (name string, version int, ok bool)
	KeptByCheck     map[string]int
	RevertedByCheck map[string]int
	PersonHost      map[string]string

	// CloudLink is the count of calls to Tomosu cloud (cloudlink.Snapshot);
	// nil when there was none.
	CloudLink *cloudlink.Report
}

// Fixed words a payload may carry, each list closed.
var (
	reasons    = wordSet("not-applicable", "handled-elsewhere", "fix-wrong", "false-positive", "other")
	routes     = wordSet("rule-fix", "model-fix", "guidance", "model-found", "runtime")
	sources    = wordSet("template", "ai-draft", "ai-drafted", "guidance", "rule", "model", "agent", "runtime")
	labels     = wordSet("Pre-merge review", "Runtime", "Pre-merge + Runtime", "pre-merge", "runtime", "pre-merge+runtime")
	severities = wordSet("critical", "high", "low", "Critical", "High", "Low")
	providers  = wordSet("openai", "anthropic", "gemini", "openai-compatible", "google", "tomosu", "anthropic-compatible", "deepseek", "mistral", "groq",
		"xai", "openrouter", "together", "fireworks", "cerebras", "moonshot", "qwen", "zai", "azure-openai", "bedrock", "ollama", "lmstudio")
	scanKinds = wordSet("cli", "ui", "run", "api", "branch scan", "public scan", "seed", "scan", "agent")
	agentKeys = wordSet("requests", "tokens_estimate", "confirmed", "doubted", "fix_unsuitable", "fixes_drafted",
		"drafts_failed", "new_patterns", "shadow", "ungrounded", "reused")
	contribKinds = wordSet("negative-example", "precision-report", "fix-template", "candidate-rule", "rule", "auto", "custom-rule", "correction")
	// A catalogue category: "01", "17", "E18", "R11", "A04", "AR21".
	reCategory = regexp.MustCompile(`^(?:[0-9]{2}|E[0-9]{2}|R[0-9]{2}|A[0-9]{2}|AR[0-9]{2})$`)
	// A runtime signal or check id from the catalogue: "R11.retry-amplification".
	reSignalID = regexp.MustCompile(`^(?:R|AR|E)[0-9]{2}\.[a-z0-9-]+(?:\.[a-z0-9-]+)?$`)
)

func wordSet(ws ...string) map[string]bool {
	m := map[string]bool{}
	for _, w := range ws {
		m[w] = true
	}
	return m
}

// word keeps w when it is in the set, else "other".
func word(set map[string]bool, w string) string {
	if set[w] {
		return w
	}
	return "other"
}

// CheckID is a rule id as it may be sent: catalogue ids as they are, Tomosu
// Agent findings by category ("ai.21"), anything else as "custom".
func CheckID(id string, known func(string) bool) string {
	if strings.HasPrefix(id, "ai.") {
		if reCategory.MatchString(strings.TrimPrefix(id, "ai.")) {
			return id
		}
		return "ai.other"
	}
	if known != nil && known(id) {
		return id
	}
	return "custom"
}

// Category is a catalogue category, or "other".
func Category(c string) string {
	if reCategory.MatchString(c) {
		return c
	}
	return "other"
}

// Build makes the payload. It reads only typed, closed fields of each
// event; free text (details, titles, files, actors, urls) is never copied.
func Build(in Input) Payload {
	pub := map[string]bool{}
	for k, v := range in.Public {
		pub[k] = v
	}
	if in.Identity != nil {
		for _, r := range in.Identity.PublicRepositories {
			pub[r.Name] = true
		}
	}
	PublicFromEvents(pub, in.Events)
	in.Public = pub
	p := Payload{PayloadVersion: PayloadVersion, InstallID: in.InstallID, EngineID: in.EngineID, EngineVersion: in.EngineVersion, RulesVersion: in.RulesVersion,
		Since: in.Since.UTC(), Until: in.Until.UTC(), Context: in.Context, Setup: in.Setup, Impact: in.Impact}
	p.Context.AgentProvider = ""
	if in.Context.AgentProvider != "" {
		p.Context.AgentProvider = word(providers, in.Context.AgentProvider)
	}
	p.Fixes.Kept, p.Fixes.Reverted = in.Kept, in.Reverted
	if len(in.Usage) > 0 {
		p.Usage = map[string]int{}
		for k, v := range in.Usage {
			if rePage.MatchString(k) {
				p.Usage[k] += v
			}
		}
		if len(p.Usage) == 0 {
			p.Usage = nil
		}
	}
	p.addCounters(in.Usage)
	p.Lifecycle, p.Integrations = in.Lifecycle, in.Integrations
	p.CloudLink = in.CloudLink.Clean()
	rules := map[string]*RuleStat{}
	rule := func(id, cat string) *RuleStat {
		id = CheckID(id, in.Known)
		r := rules[id]
		if r == nil {
			r = &RuleStat{CheckID: id, Category: Category(cat)}
			if in.RuleInfo != nil && id != "custom" && !strings.HasPrefix(id, "ai.") {
				if n, v, ok := in.RuleInfo(id); ok {
					r.Name, r.CheckVersion = cleanRuleName(n), v
				}
			}
			rules[id] = r
		}
		return r
	}
	targets := map[string]*Target{}
	target := func(kind, name string) *Target {
		if name == "" {
			return nil
		}
		a := Alias(in.Salt, kind, name)
		t := targets[a]
		if t == nil {
			t = &Target{Alias: a, Kind: kind}
			if kind == "repository" {
				t.Name = in.repoLabel(name)
				t.TeamKey, t.PRIHandle = in.teamKey(name), in.priHandle(name)
			}
			targets[a] = t
		}
		return t
	}
	var latestSignals map[string]int
	latestActive, sawActive := 0, false
	hoursFix := map[string][]float64{}
	var hoursMerge []float64
	for _, e := range in.Events {
		switch e.Kind {
		case events.KindScan:
			p.Scans.Scans++
			if scanFailed(e) {
				p.Scans.Failed++
			}
			p.Scans.Findings += e.Count
			bump(&p.Scans.Kinds, word(scanKinds, e.Source), 1)
			for k, n := range intMap(e.Data["by_category"]) {
				bump(&p.Scans.ByCategory, Category(strings.TrimPrefix(k, "ai.")), n)
			}
			for k, n := range intMap(e.Data["by_check"]) {
				bump(&p.Scans.ByCheck, CheckID(k, in.Known), n)
				rule(k, "").Shown += n
			}
			for k, n := range intMap(e.Data["by_route"]) {
				bump(&p.Scans.ByRoute, word(routes, k), n)
			}
			for k, n := range intMap(e.Data["by_severity"]) {
				bump(&p.Scans.BySeverity, strings.ToLower(word(severities, k)), n)
			}
			for k, n := range intMap(e.Data["by_label"]) {
				bump(&p.Scans.ByLabel, word(labels, k), n)
			}
			if t := target("repository", e.Repo); t != nil {
				t.Scans++
				t.Findings = e.Count
				t.Size = sizeBucket(e.Count)
				if l, _ := e.Data["language"].(string); languages[l] {
					t.Language = l
				}
				if fw := frameworksOf(e.Data["frameworks"]); len(fw) > 0 {
					t.Frameworks = fw
				}
			}
			p.addScan(e)
			p.addScanRecord(e, in)
		case events.KindFindings:
			if t := target("repository", e.Repo); t != nil {
				t.Findings = e.Count
				t.Size = sizeBucket(e.Count)
			}
		case events.KindReaction:
			r := rule(e.CheckID, e.Category)
			agent := isAgent(e)
			if agent {
				r.ByAgent++
			}
			if rt, _ := e.Data["route"].(string); rt != "" {
				bump(&r.Routes, word(routes, rt), 1)
			}
			t := target("repository", e.Repo)
			switch e.Label {
			case "accepted":
				r.Accepted++
				if t != nil {
					t.Accepted++
				}
				if fs, ok := e.Data["fix_source"].(string); ok {
					bump(&r.FixSources, word(sources, fs), 1)
				}
				if h, ok := e.Data["time_to_fix_hours"].(float64); ok && h >= 0 && !agent {
					hoursFix[r.CheckID] = append(hoursFix[r.CheckID], h)
				}
			case "rejected":
				r.Rejected++
				if t != nil {
					t.Rejected++
				}
				bump(&r.Reasons, word(reasons, e.Detail), 1)
			}
			if b, _ := e.Data["impact"].(string); b != "" {
				bump(&p.ImpactCounts, word(impactBuckets, b), 1)
				bump(&r.Impact, word(impactBuckets, b), 1)
			}
			if e.Service != "" {
				target("service", e.Service)
			}
		case events.KindFixPR:
			fs, _ := e.Data["fix_source"].(string)
			fs = word(sources, fs)
			r := rule(e.CheckID, e.Category)
			switch e.Label {
			case "opened":
				bump(&p.Fixes.Opened, fs, 1)
				if am, _ := e.Data["auto_merge"].(bool); am {
					p.Fixes.AutoMerge++
				}
			case "merged":
				bump(&p.Fixes.Merged, fs, 1)
				r.Merged++
				if t := target("repository", e.Repo); t != nil {
					t.Merged++
				}
				if h, ok := e.Data["hours_to_merge"].(float64); ok && h >= 0 {
					hoursMerge = append(hoursMerge, h)
				}
			case "closed":
				bump(&p.Fixes.Closed, fs, 1)
				r.Closed++
			}
		case events.KindModelRun:
			p.Agent.Runs++
			for k, v := range e.Data {
				if agentKeys[k] {
					bump(&p.Agent.Counts, k, toInt(v))
				}
			}
		case events.KindSignals:
			// Each event is a snapshot of the signals active at that moment, so
			// the payload carries the latest snapshot, not a sum of snapshots
			// (a sum counted the same signal once per snapshot).
			// The running engine names the firing signals (by_signal); an
			// older one only counted them.
			latestSignals = map[string]int{}
			for k, n := range intMap(e.Data["by_signal"]) {
				if reSignalID.MatchString(k) && n > 0 {
					latestSignals[k] = n
				}
			}
			latestActive, sawActive = e.Count, true
		case events.KindContribution:
			bump(&p.Contributions, word(contribKinds, e.Label), 1)
			bump(&p.ContribTarget, contribTarget(e.Detail), 1)
		case events.KindSetting:
			if in.SettingNames[e.Detail] {
				bump(&p.Settings, e.Detail, 1)
			} else {
				bump(&p.Settings, "other", 1)
			}
		case events.KindAccess:
			p.Access++
		case events.KindPublish:
			bump(&p.Surfaces.Published, word(codeHosts, strings.ToLower(e.Label)), 1)
		}
	}
	for k, n := range latestSignals {
		bump(&p.Runtime, k, n)
	}
	if sawActive && latestActive > 0 && len(latestSignals) == 0 {
		bump(&p.Runtime, "active", latestActive)
	}
	p.People.Active = people(in.Events)
	p.addDetails(in)
	p.addPeopleActivity(in)
	p.addRepoOwners(in, targetRepos(in.Events))
	if len(in.Usage) > 0 {
		p.UsageSnapshot = map[string]int{}
		for k, n := range in.Usage {
			p.UsageSnapshot[k] = n
		}
	}
	for id, n := range in.KeptByCheck {
		if n > 0 {
			rule(id, categoryOfID(id)).Kept += n
		}
	}
	for id, n := range in.RevertedByCheck {
		if n > 0 {
			rule(id, categoryOfID(id)).Reverted += n
		}
	}
	p.Lifecycle = activeDays(p.Lifecycle, in.Events)
	if in.Impact == nil && len(p.ImpactCounts) > 0 {
		p.Impact = shares(p.ImpactCounts)
	}
	for id, hs := range hoursFix {
		rules[id].MedianHoursToFix = median(hs)
	}
	p.Fixes.MedianHoursToMerge = median(hoursMerge)
	for _, r := range rules {
		if r.Shown+r.Accepted+r.Rejected+r.Merged+r.Closed+r.Kept+r.Reverted > 0 {
			p.Rules = append(p.Rules, *r)
		}
	}
	sort.Slice(p.Rules, func(i, j int) bool { return p.Rules[i].CheckID < p.Rules[j].CheckID })
	for _, t := range targets {
		p.Targets = append(p.Targets, *t)
	}
	sort.Slice(p.Targets, func(i, j int) bool { return p.Targets[i].Alias < p.Targets[j].Alias })
	return p
}

// categoryOfID is the category part of a rule id ("22" of "22.retry-...").
func categoryOfID(id string) string {
	c, _, _ := strings.Cut(strings.TrimPrefix(id, "ai."), ".")
	return c
}

// cleanRuleName keeps a catalogue rule's name as short plain text.
func cleanRuleName(n string) string {
	n = strings.TrimSpace(nameDropper.Replace(n))
	if r := []rune(n); len(r) > 120 {
		n = string(r[:120])
	}
	return n
}

// rePage is a page or feature name as the console counts it: lowercase
// words, dots and dashes ("page.findings", "feature.auto-fix").
var rePage = regexp.MustCompile(`^(?:page|feature)\.[a-z0-9-]{1,40}$`)

func isAgent(e events.Event) bool {
	return strings.HasPrefix(e.Actor, "agent") || strings.Contains(e.Source, "agent") || strings.HasPrefix(e.Source, "mcp")
}

func bump(m *map[string]int, k string, n int) {
	if n == 0 {
		return
	}
	if *m == nil {
		*m = map[string]int{}
	}
	(*m)[k] += n
}

func toInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(math.Round(x))
	case int:
		return x
	case int64:
		return int(x)
	}
	return 0
}

func intMap(v any) map[string]int {
	out := map[string]int{}
	switch m := v.(type) {
	case map[string]any:
		for k, x := range m {
			out[k] += toInt(x)
		}
	case map[string]int:
		for k, x := range m {
			out[k] += x
		}
	}
	return out
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	m := s[len(s)/2]
	if len(s)%2 == 0 {
		m = (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	return math.Round(m*10) / 10
}

func sizeBucket(n int) string {
	switch {
	case n == 0:
		return "0"
	case n < 10:
		return "1-9"
	case n < 50:
		return "10-49"
	case n < 200:
		return "50-199"
	}
	return "200+"
}

// Alias is a stable look-alike name for a repository or service: readable,
// the same on every upload from this install, and impossible to turn back
// into the real name without this install's secret salt.
func Alias(salt []byte, kind, name string) string {
	m := hmac.New(sha256.New, salt)
	m.Write([]byte(kind + "\x00" + name))
	sum := m.Sum(nil)
	prefix := "repo"
	switch kind {
	case "service":
		prefix = "svc"
	case "person":
		prefix = "user"
	}
	return prefix + "-" + adjectives[int(sum[0])%len(adjectives)] + "-" + nouns[int(sum[1])%len(nouns)] + "-" + hex.EncodeToString(sum[2:4])
}

var adjectives = []string{"amber", "brisk", "calm", "clear", "coral", "crisp", "dawn", "deep", "dusky", "eager",
	"early", "fair", "fern", "fleet", "gentle", "gold", "grand", "green", "hazel", "honest",
	"ivory", "jade", "keen", "kind", "late", "lively", "lucky", "lunar", "mellow", "misty",
	"modest", "noble", "north", "olive", "pale", "plain", "proud", "quick", "quiet", "rapid",
	"ruby", "rustic", "sage", "silver", "solar", "steady", "still", "stone", "sunny", "swift",
	"tall", "tidy", "true", "velvet", "vivid", "warm", "west", "wild", "wise", "young"}

var nouns = []string{"anchor", "aspen", "badger", "beacon", "birch", "brook", "canyon", "cedar", "comet", "crane",
	"delta", "dune", "eagle", "ember", "falcon", "field", "fjord", "forest", "fox", "glacier",
	"harbor", "hawk", "heron", "hill", "island", "jasper", "lake", "lark", "maple", "meadow",
	"mesa", "moon", "oak", "orbit", "otter", "pebble", "pine", "prairie", "quartz", "raven",
	"reef", "ridge", "river", "robin", "sparrow", "spruce", "star", "summit", "thistle", "tide",
	"trail", "valley", "violet", "willow", "wolf", "wren", "yarrow", "zephyr", "cove", "bay"}
