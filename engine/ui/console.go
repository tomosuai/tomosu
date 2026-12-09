// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// The console: dashboard, settings, rules catalogue and editor,
// integrations, contributions, indexes and setup health. The engine supplies
// a Console; without one these pages say they are not available here.
// Everything that changes something needs the UI token and is recorded in
// the operations log.

import (
	"context"
	"github.com/tomosuai/tomosu/engine/rulegen"
	"html/template"
	"net/http"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/ghapp"
)

// Console supplies the console pages.
type Console interface {
	Events(f events.Filter) ([]events.Event, error)
	Facets() (repos, services, envs []string)
	Digest(since time.Time) *agentmem.Digest

	Settings() []Setting
	SaveSettings(changes map[string]string, actor string) (SaveResult, error)

	Rules() []RuleRow
	Rule(id string) (*RuleDetail, error)
	CustomizeRule(id, actor string) (string, error)
	TestRule(id, yaml string) (*RuleTest, error)
	SaveRule(id, yaml, actor string) (*RuleTest, error)
	RollbackRule(id string, version int, actor string) error

	Integrations() []Integration
	TestIntegration(host string) (string, error)

	Contributions() []Contribution
	// PreviewRule builds a rule from the rule builder's answers and tests
	// it; CreateRule saves it as one of the user's rules (in shadow).
	PreviewRule(spec rulegen.Spec) (*RuleDraft, error)
	CreateRule(spec rulegen.Spec, actor string) (string, error)
	PrepareContribution(source string) (*ContributionDraft, error)
	SubmitContribution(d ContributionDraft, actor string) (*Contribution, error)

	Indexes() IndexesView
	Health() []HealthCheck
}

// Setting is one setting as the settings page shows it.
type Setting struct {
	Key, Value, Source, Variable, About, Group string
	Secret                                     bool // stored in .env, shown masked, never sent back to the page
	FromEnv                                    bool // set by a real environment variable: the page cannot override it
	NeedsRestart                               bool
	// Stores lists the code index storages a field belongs to (run.index_*),
	// so the Settings page shows only the fields of the one chosen; empty
	// means it is always shown.
	Stores string
	// Providers lists the model providers a field belongs to (llm.*_api_key,
	// llm.base_url), so the Settings page shows only the chosen one's; empty
	// means it is always shown.
	Providers string
}

// ModelLister asks the model provider the Settings form describes which
// models it offers, before anything is saved.
type ModelLister interface {
	ListModels(changes map[string]string) ([]string, error)
}

// IndexStoreTester checks the code index storage the Settings form
// describes, before it is saved.
type IndexStoreTester interface {
	TestIndexStore(changes map[string]string) IndexStoreTest
}

// IndexStoreTest is what a connection test found.
type IndexStoreTest struct {
	OK       bool      `json:"ok"`
	Location string    `json:"location,omitempty"`
	Packages int       `json:"packages"`
	Newest   time.Time `json:"newest,omitzero"`
	Message  string    `json:"message,omitempty"`
	Problem  string    `json:"problem,omitempty"`
}

// SaveResult says what a save did.
type SaveResult struct {
	Saved   []string `json:"saved"`
	Restart bool     `json:"restart"`
	File    string   `json:"file"`
	EnvFile string   `json:"env_file,omitempty"`
}

// RuleRow is one rule in the catalogue.
type RuleRow struct {
	ID, Name, Category, Kind, Status, Tier, Origin string // Origin: shipped, custom, proposed
	CategoryName                                   string
	Pro                                            bool
	Implemented                                    bool
	// Analyzer is "cel" or "go:<name>", and Version the rule's version,
	// so reports can say what kind of detector found something.
	Analyzer                  string
	Version                   int
	Shown, Accepted, Rejected int
	// Languages is the rule's scope (python, go, sql, ...); empty for runtime
	// signals and for Pro rules.
	Languages []string `json:",omitempty"`
}

// RuleDetail is one rule for the editor. YAML is empty for Pro rules: their
// detection logic is never shown.
type RuleDetail struct {
	RuleRow
	YAML     string
	Risk     string
	Prevents string
	Fix      string
	// Notes says why a catalogue entry is not (yet) a rule of its own:
	// covered by another rule, left to Tomosu Agent, or waiting for an engine
	// capability.
	Notes    string
	Versions []RuleVersion
	Editable bool
	// Examples are a local rule's test examples: for a proposed rule, the
	// accepted code it flags and the checked fix it passes.
	Examples []RuleExample
	// Publisher says where the rule in use comes from and who signed it, and
	// Defined the files it was assembled from, when known (review R2).
	Publisher string
	Defined   []string
}

// RuleVersion is a saved version of a custom rule.
type RuleVersion struct {
	Version int
	At      time.Time
	Actor   string
}

// RuleTest is the result of testing a rule.
type RuleTest struct {
	OK         bool
	NoExamples bool // the rule has no examples yet
	Errors     []string
	Examples   []string // PASS/FAIL lines from its examples
	Matches    []string // where it matches the engine's indexed code
}

// Integration is one code host.
type Integration struct {
	Host, Name   string
	Configured   bool
	TokenVar     string
	TokenSet     bool
	Repo         string
	Reports      string // what it posts
	Snippet      string // CI file to add
	SnippetFile  string
	LastActivity string
}

// RuleDraft is a rule the builder made, before it is saved.
type RuleDraft struct {
	ID       string
	YAML     string
	BadLines []int
	Test     *RuleTest
}

// Contribution is one contribution and its status.
type Contribution struct {
	ID, Kind, Title, Status, URL, Target, Actor string
	// Source is what it was made from: finding:<id> or rule:<id>.
	Source string `json:",omitempty"`
	At     time.Time
	// PR is the pull request number once the person created it on GitHub
	// (found by RefreshProposals).
	PR int `json:"pr,omitempty"`
	// Sources are the items an Auto Contribute batch carried (finding:<id>,
	// rule:<id>), so they are not sent again.
	Sources []string `json:"sources,omitempty"`
}

// AutoPart is one part of an Auto Contribute batch: a pull request opened
// directly (Pull), or one GitHub proposal link.
type AutoPart struct {
	ID, Title, URL string
	Items, Passing int
	Pull           bool
	// Skipped names items too big for any GitHub link.
	Skipped []string
}

// ContribPlan is an Auto Contribute plan: what will be sent, merged or
// left out, for a person to check before Apply plan.
type ContribPlan struct {
	ID, Repo, Actor string
	At              time.Time
	Items           []ContribPlanItem
	Send, Merge     int
	Leave           int
	Summary         string
	// Agent names the agent that helped, "" when none did; AgentNote says
	// why it could not.
	Agent, AgentNote string
	Applied          bool
}

// ContribPlanItem is one item of a plan. Decision is send, merge (into
// the item titled Into) or leave, with Reason.
type ContribPlanItem struct {
	Key, Title, Kind, Source string
	Decision, Into, Reason   string
	// Status says whether its rule passes its examples: passes, needs
	// work, or example (no rule to test).
	Status string
	Files  int
}

// ContributorMemory keeps the contributor's credit and sign-off, so every
// contribution form after the first one comes filled in.
type ContributorMemory interface {
	SavedContributor() (credit, signoff string)
	RememberContributor(credit, signoff string)
}

// AutoContributor plans and sends everything not yet sent. The running
// engine's console implements it.
type AutoContributor interface {
	PlanBatch(ctx context.Context, ds []ContributionDraft, actor string, progress func(step string, pct int)) (*ContribPlan, error)
	ContribPlan(id string) *ContribPlan
	ApplyBatch(ctx context.Context, id string, keep map[string]bool, signoff, credit, actor, token string, progress func(step string, pct int)) ([]AutoPart, string, error)
}

// ContributionDraft is what will be sent, for the user to review and edit.
type ContributionDraft struct {
	Source  string // finding:<id> or rule:<id>
	Kind    string // precision-report, negative-example, rule
	Title   string
	Body    string            // the description sent with it
	Files   map[string]string // path -> content, editable
	Target  string            // where it goes: owner/repo, or "bundle"
	SignOff string            // "Name <email>"; required
	Credit  string
}

// IndexesView is the indexes and storage page.
type IndexesView struct {
	Dir      string
	Store    string
	Indexes  []IndexRow
	Errors   []string
	LastPull string
}

// IndexRow is one loaded index.
type IndexRow struct {
	Repo, Commit, Version, Services, Path string
	Files                                 int
	Age                                   string
	// What the index actually holds, so a reader can see what the checks
	// run against instead of only a file count.
	Size      string
	Languages string
	Lines     int
	Sites     int
	Kinds     []KindCount
	Contents  []IndexFileRow
}

// KindCount is one kind of site and how many of it an index holds.
type KindCount struct {
	Kind string
	N    int
}

// IndexFileRow is one file inside an index.
type IndexFileRow struct {
	Path, Language string
	Lines, Sites   int
	Kinds          []KindCount
	ParseErrors    int
}

// HealthCheck is one setup check.
type HealthCheck struct {
	Name, Status, Detail, Fix string // Status: ok, warn, bad
}

func (s *server) consoleOff(w http.ResponseWriter, page, title string) bool {
	if s.cfg.Console != nil {
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = consoleTmpl.ExecuteTemplate(w, "off", map[string]any{"Page": page, "Title": title})
	return true
}

var consoleTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`{{define "off"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Title}}</title>{{template "style"}}</head><body><main>
{{template "nav" .Page}}<h1>{{.Title}}</h1><div class="banner">This page needs the running engine (<span class="code">run</span>).</div></main></body></html>{{end}}`))

// PatternRow is a pattern the agent found that people have accepted, and
// how far it is from becoming a rule.
type PatternRow struct {
	Key, Category, CategoryName, Title string
	Accepted, Rejected, Count, Repos   int
	// RuleID and RuleStatus name the rule proposed from it, once there is
	// one (status shadow: tests pass; candidate: a person finishes it).
	RuleID, RuleStatus string
	FindingIDs         []string
}

// RuleProposer turns accepted agent findings into rules. The running
// engine's console implements it.
type RuleProposer interface {
	AgentPatterns() []PatternRow
	ProposeRule(key, actor string) (id, status string, err error)
}

// RuleExample is one example a local rule was made from or is tested with.
type RuleExample struct {
	Kind, File, Code string // Kind: flags (positive) or passes (negative)
}

// RuleCorrector copies a rejected finding's rule into the user's rules with
// the rejected code as a negative example. The running engine's console
// implements it.
type RuleCorrector interface {
	CorrectRule(findingID, actor string) (id, note string, err error)
}

// GitHubProposer proposes a contribution through GitHub's web flow: a link
// that opens the rules repository's "new file" page, prefilled, so GitHub
// forks it and opens the pull request in the contributor's own account.
type GitHubProposer interface {
	ContribGitHubRepo() string
	ProposeOnGitHub(d ContributionDraft, actor string) (string, *Contribution, error)
}

// ProposalTracker follows contributions proposed on GitHub to the pull
// request each became, and records whether it is open, merged or closed.
type ProposalTracker interface {
	RefreshProposals(ctx context.Context, token string, h ghapp.Hosts)
}
