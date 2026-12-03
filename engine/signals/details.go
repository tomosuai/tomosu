// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package signals

// Detailed sections of the learning signals: every scan,
// the open findings, runtime, the rules catalogue, the context graph and
// contributions, so Tomosu cloud's admin page can show each customer's scans,
// repositories, people and organizations.
//
// Who and what is named: the owner decided (2026-11-21) to collect the names
// of the people who use the engine (GitHub login, user id and display name),
// the organizations its GitHub App belongs to, and the names of public
// repositories. These are kept in one section, Identity, sent only while
// cloud.channels.identity is on (the default). Everywhere else people and
// repositories appear under look-alike names, which Identity maps back to
// real ones. Source code, file paths, function and service names, private
// repository names, secrets, raw logs and anything typed are never sent.

import (
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/events"
)

// Identity names the people, organizations and public repositories behind
// the look-alike names. Sent only while cloud.channels.identity is on.
type Identity struct {
	People             []Person     `json:"people,omitempty"`
	Organizations      []Org        `json:"organizations,omitempty"`
	PublicRepositories []PublicRepo `json:"public_repositories,omitempty"`
	// RepoOwners names the organization (or account) each repository in the
	// payload belongs to, private ones included, by its keys.
	RepoOwners []RepoOwner `json:"repo_owners,omitempty"`
}

// RepoOwner is one repository's organization.
type RepoOwner struct {
	RepoKey string `json:"repo_key"`
	TeamKey string `json:"team_key,omitempty"`
	Owner   string `json:"owner"`
	Host    string `json:"host,omitempty"`
}

// Person is someone who signed in to this engine or acted in it.
type Person struct {
	// Key is the person's look-alike name, used in scan_log.by.
	Key      string `json:"key"`
	Login    string `json:"login"`
	GitHubID int64  `json:"github_id,omitempty"`
	Name     string `json:"name,omitempty"`
	Host     string `json:"host,omitempty"` // github, gitlab, bitbucket
	// UserID is the person's id on GitLab (a number) or Bitbucket (a uuid).
	UserID   string `json:"user_id,omitempty"`
	LastSeen string `json:"last_seen,omitempty"`
}

// Org is an organization (or personal account) the engine's GitHub App
// belongs to.
type Org struct {
	Login string `json:"login"`
	Type  string `json:"type,omitempty"` // Organization or User
	Host  string `json:"host,omitempty"`
}

// PublicRepo maps a public repository's hidden key to its real name.
type PublicRepo struct {
	Alias string `json:"alias"`
	Name  string `json:"name"`
}

// ScanRecord is one scan.
type ScanRecord struct {
	At      string `json:"at"`       // UTC, to the minute
	Repo    string `json:"repo"`     // the public name, or "Private repo"
	RepoKey string `json:"repo_key"` // hidden key that tells repositories apart
	// TeamKey is the same repository's key on every computer of the team
	// (from the Tomosu cloud account).
	TeamKey    string         `json:"team_key,omitempty"`
	Kind       string         `json:"kind"`
	By         string         `json:"by,omitempty"` // look-alike name of the person
	Visibility string         `json:"visibility,omitempty"`
	CI         string         `json:"ci,omitempty"`
	Format     string         `json:"format,omitempty"`
	DurationMs int            `json:"duration_ms,omitempty"`
	Files      int            `json:"files,omitempty"`
	Findings   int            `json:"findings"`
	Failed     bool           `json:"failed,omitempty"`
	BySeverity map[string]int `json:"by_severity,omitempty"`
	ByLabel    map[string]int `json:"by_label,omitempty"`
	ByCategory map[string]int `json:"by_category,omitempty"`
	ByRoute    map[string]int `json:"by_route,omitempty"`
}

// MaxScanRecords bounds scan_log per upload.
const MaxScanRecords = 200

// FindingFact is one finding, reduced to what may be sent.
type FindingFact struct {
	Repo, Service, CheckID, Category, Severity, Origin, Route, Fix, Status string
	Confidence                                                             float64
	CreatedAt                                                              time.Time
}

// FindingStats is the state of the findings at the time of the upload.
type FindingStats struct {
	Total        int            `json:"total"`
	ByStatus     map[string]int `json:"by_status,omitempty"`
	BySeverity   map[string]int `json:"by_severity,omitempty"`
	ByOrigin     map[string]int `json:"by_origin,omitempty"`
	ByCategory   map[string]int `json:"by_category,omitempty"`
	ByCheck      map[string]int `json:"by_check,omitempty"`
	ByRoute      map[string]int `json:"by_route,omitempty"`
	ByFix        map[string]int `json:"by_fix,omitempty"`
	ByConfidence map[string]int `json:"by_confidence,omitempty"`
	ByAge        map[string]int `json:"by_age,omitempty"`
	Services     int            `json:"services,omitempty"`
	ByRepo       []RepoFindings `json:"by_repo,omitempty"`
}

// RepoFindings is one repository's open findings.
type RepoFindings struct {
	Repo       string         `json:"repo"` // the public name, or "Private repo"
	RepoKey    string         `json:"repo_key"`
	TeamKey    string         `json:"team_key,omitempty"`
	Open       int            `json:"open"`
	BySeverity map[string]int `json:"by_severity,omitempty"`
	ByOrigin   map[string]int `json:"by_origin,omitempty"`
	ByCategory map[string]int `json:"by_category,omitempty"`
	ByCheck    map[string]int `json:"by_check,omitempty"`
}

// RuntimeStats is what the running engine receives and finds in production.
type RuntimeStats struct {
	ItemsReceived  uint64 `json:"items_received"`
	ItemsAccepted  uint64 `json:"items_accepted"`
	ItemsDropped   uint64 `json:"items_dropped"`
	Spans          uint64 `json:"spans,omitempty"`
	Mode           string `json:"mode,omitempty"`
	Services       int    `json:"services"`
	CodeIndexes    int    `json:"code_indexes"`
	ActiveSignals  int    `json:"active_signals"`
	ActiveFindings int    `json:"active_findings"`
	// Counters says the item and span counts are the change since the last
	// confirmed upload ("since-last-upload"); before payloads said nothing
	// and sent running totals.
	Counters string `json:"counters,omitempty"`
}

// RulesStats is the rules catalogue the engine runs.
type RulesStats struct {
	Total      int            `json:"total"`
	Pro        int            `json:"pro,omitempty"`
	Custom     int            `json:"custom,omitempty"`
	ByTier     map[string]int `json:"by_tier,omitempty"`
	ByStatus   map[string]int `json:"by_status,omitempty"`
	ByKind     map[string]int `json:"by_kind,omitempty"`
	ByCategory map[string]int `json:"by_category,omitempty"`
}

// GraphStats is the size of the Production Context Graph.
type GraphStats struct {
	Nodes        map[string]int `json:"nodes,omitempty"`
	Edges        map[string]int `json:"edges,omitempty"`
	Repos        int            `json:"repos"`
	MoreRepos    int            `json:"more_repos,omitempty"`
	LockedLayers int            `json:"locked_layers,omitempty"`
}

var (
	reWord = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)
	// A GitHub, GitLab or Bitbucket login.
	reLogin     = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,38})$`)
	reRepoName  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	tiers       = wordSet("unassigned", "community", "pro")
	statuses    = wordSet("candidate", "shadow", "active", "trusted", "retired")
	checkKinds  = wordSet("pre-merge", "runtime")
	fixKinds    = wordSet("template", "guidance", "ai-draft", "none")
	findStates  = wordSet("open", "accepted", "rejected")
	visibility  = wordSet("public", "private")
	nameDropper = strings.NewReplacer("<", "", ">", "", "\n", " ", "\r", " ", "\t", " ")
)

// CleanPerson keeps a person only with a valid login, and the name as
// plain, short text.
func CleanPerson(salt []byte, p Person) (Person, bool) {
	if !reLogin.MatchString(p.Login) {
		return Person{}, false
	}
	p.Name = strings.TrimSpace(nameDropper.Replace(p.Name))
	if r := []rune(p.Name); len(r) > 100 {
		p.Name = string(r[:100])
	}
	p.Host = strings.ToLower(p.Host)
	if p.Host == "" || !codeHosts[p.Host] {
		p.Host = "github"
	}
	if p.GitHubID < 0 {
		p.GitHubID = 0
	}
	if p.Host != "github" {
		p.GitHubID = 0
	}
	if p.UserID != "" && !reUserID.MatchString(p.UserID) {
		p.UserID = ""
	}
	p.Key = PersonKey(salt, p.Host, p.Login)
	return p, true
}

// IsPublicRepoName says a name looks like owner/name.
func IsPublicRepoName(s string) bool { return reRepoName.MatchString(s) }

// IsLogin says a string looks like a GitHub login.
func IsLogin(s string) bool { return reLogin.MatchString(s) }

func contribTarget(detail string) string {
	d := strings.ToLower(detail)
	switch {
	case strings.Contains(d, "pull request"), strings.Contains(d, "propose"):
		return "pull-request"
	case strings.Contains(d, "bundle"):
		return "bundle"
	}
	return "other"
}

// Repository labels: a public repository is shown by
// its real name while cloud.channels.identity is on; any other repository is
// shown as "Private repo" (or "Public repo" with identity off). A hidden key,
// the look-alike name, still tells repositories apart.
const (
	PrivateRepo     = "Private repo"
	PublicRepoLabel = "Public repo"
)

// repoKey is a repository's hidden key (its look-alike name).
func (in Input) repoKey(repo string) string {
	if repo == "" {
		return ""
	}
	return Alias(in.Salt, "repository", repo)
}

// repoLabel is what a repository is shown as.
func (in Input) repoLabel(repo string) string {
	switch {
	case repo == "":
		return ""
	case !in.Public[repo] || !IsPublicRepoName(repo):
		return PrivateRepo
	case in.Identity != nil:
		return repo
	}
	return PublicRepoLabel
}

// addScanRecord adds one scan to scan_log.
func (p *Payload) addScanRecord(e events.Event, in Input) {
	if len(p.ScanLog) >= MaxScanRecords {
		return
	}
	r := ScanRecord{At: e.At.UTC().Truncate(time.Minute).Format(time.RFC3339), Repo: in.repoLabel(e.Repo), RepoKey: in.repoKey(e.Repo), Kind: word(scanKinds, e.Source),
		Findings: e.Count, TeamKey: in.teamKey(e.Repo)}
	if IsPersonActor(e.Actor) {
		r.By = PersonKey(in.Salt, in.actorHost(e), e.Actor)
	}
	if v, _ := e.Data["visibility"].(string); v != "" {
		r.Visibility = word(visibility, v)
	} else if e.Source == "public scan" {
		r.Visibility = "public"
	}
	if h, _ := e.Data["ci"].(string); h != "" {
		r.CI = word(ciHosts, h)
	}
	if f, _ := e.Data["format"].(string); f != "" {
		r.Format = word(formats, f)
	}
	if ms, ok := e.Data["duration_ms"].(float64); ok && ms >= 0 {
		r.DurationMs = int(ms)
	}
	r.Files = toInt(e.Data["files"])
	r.Failed = scanFailed(e)
	for k, n := range intMap(e.Data["by_severity"]) {
		bump(&r.BySeverity, strings.ToLower(word(severities, k)), n)
	}
	for k, n := range intMap(e.Data["by_label"]) {
		bump(&r.ByLabel, word(labels, k), n)
	}
	for k, n := range intMap(e.Data["by_category"]) {
		bump(&r.ByCategory, Category(strings.TrimPrefix(k, "ai.")), n)
	}
	for k, n := range intMap(e.Data["by_route"]) {
		bump(&r.ByRoute, word(routes, k), n)
	}
	p.ScanLog = append(p.ScanLog, r)
}

// addDetails adds the findings, runtime, rules, graph and identity sections.
func (p *Payload) addDetails(in Input) {
	if in.Findings != nil {
		p.Findings = findingStats(in)
	}
	p.RuntimeStats = in.Runtime
	if p.RuntimeStats != nil && p.RuntimeStats.Mode != "" {
		p.RuntimeStats.Mode = word(loadModes, p.RuntimeStats.Mode)
	}
	if p.RuntimeStats != nil && p.RuntimeStats.Counters != CountersSinceLastUpload {
		p.RuntimeStats.Counters = ""
	}
	if in.Rules != nil {
		r := *in.Rules
		r.ByTier = closedMap(r.ByTier, tiers)
		r.ByStatus = closedMap(r.ByStatus, statuses)
		r.ByKind = closedMap(r.ByKind, checkKinds)
		cats := map[string]int{}
		for k, n := range r.ByCategory {
			cats[Category(k)] += n
		}
		r.ByCategory = cats
		p.RulesCatalog = &r
	}
	if in.Graph != nil {
		g := *in.Graph
		g.Nodes, g.Edges = wordMap(g.Nodes), wordMap(g.Edges)
		p.Graph = &g
	}
	if in.Identity != nil {
		p.Identity = cleanIdentity(in)
	}
}

func findingStats(in Input) *FindingStats {
	s := &FindingStats{}
	repos := map[string]*RepoFindings{}
	services := map[string]bool{}
	now := in.Until
	if now.IsZero() {
		now = time.Now()
	}
	for _, f := range in.Findings {
		s.Total++
		status := word(findStates, f.Status)
		bump(&s.ByStatus, status, 1)
		if status != "open" {
			continue
		}
		sev := strings.ToLower(word(severities, f.Severity))
		origin := word(labels, f.Origin)
		bump(&s.BySeverity, sev, 1)
		bump(&s.ByOrigin, origin, 1)
		bump(&s.ByCategory, Category(strings.TrimPrefix(f.Category, "ai.")), 1)
		bump(&s.ByCheck, CheckID(f.CheckID, in.Known), 1)
		if f.Route != "" {
			bump(&s.ByRoute, word(routes, f.Route), 1)
		}
		fix := f.Fix
		if fix == "" {
			fix = "none"
		}
		bump(&s.ByFix, word(fixKinds, fix), 1)
		bump(&s.ByConfidence, confidenceBucket(f.Confidence), 1)
		if !f.CreatedAt.IsZero() {
			bump(&s.ByAge, ageBucket(now.Sub(f.CreatedAt)), 1)
		}
		if f.Service != "" {
			services[f.Service] = true
		}
		if f.Repo != "" {
			key := in.repoKey(f.Repo)
			r := repos[key]
			if r == nil {
				r = &RepoFindings{Repo: in.repoLabel(f.Repo), RepoKey: key, TeamKey: in.teamKey(f.Repo)}
				repos[key] = r
			}
			r.Open++
			bump(&r.BySeverity, sev, 1)
			bump(&r.ByOrigin, origin, 1)
			bump(&r.ByCategory, Category(strings.TrimPrefix(f.Category, "ai.")), 1)
			bump(&r.ByCheck, CheckID(f.CheckID, in.Known), 1)
		}
	}
	s.Services = len(services)
	for _, r := range repos {
		s.ByRepo = append(s.ByRepo, *r)
	}
	sort.Slice(s.ByRepo, func(i, j int) bool { return s.ByRepo[i].RepoKey < s.ByRepo[j].RepoKey })
	return s
}

func confidenceBucket(c float64) string {
	if c > 1 {
		c /= 100
	}
	switch {
	case c <= 0:
		return "unknown"
	case c < 0.5:
		return "<50"
	case c < 0.7:
		return "50-69"
	case c < 0.9:
		return "70-89"
	}
	return "90+"
}

func ageBucket(d time.Duration) string {
	switch {
	case d < 24*time.Hour:
		return "<1d"
	case d < 7*24*time.Hour:
		return "1-7d"
	case d < 30*24*time.Hour:
		return "8-30d"
	}
	return "30d+"
}

func closedMap(m map[string]int, set map[string]bool) map[string]int {
	if len(m) == 0 {
		return nil
	}
	out := map[string]int{}
	for k, n := range m {
		out[word(set, k)] += n
	}
	return out
}

func wordMap(m map[string]int) map[string]int {
	if len(m) == 0 {
		return nil
	}
	out := map[string]int{}
	for k, n := range m {
		if !reWord.MatchString(k) {
			k = "other"
		}
		out[k] += n
	}
	return out
}

// cleanIdentity keeps valid logins and repository names only, maps public
// repositories to their look-alike names, and sorts everything.
func cleanIdentity(in Input) *Identity {
	id := &Identity{}
	seen := map[string]bool{}
	for _, p := range in.Identity.People {
		if c, ok := CleanPerson(in.Salt, p); ok && !seen[c.Key] {
			seen[c.Key] = true
			id.People = append(id.People, c)
		}
	}
	sort.Slice(id.People, func(i, j int) bool { return id.People[i].Login < id.People[j].Login })
	orgs := map[string]bool{}
	for _, o := range in.Identity.Organizations {
		h := strings.ToLower(o.Host)
		if !codeHosts[h] {
			h = "github"
		}
		ok := strings.ToLower(h + ":" + o.Login)
		if !reLogin.MatchString(o.Login) || orgs[ok] {
			continue
		}
		orgs[ok] = true
		o.Type = word(wordSet("Organization", "User"), o.Type)
		o.Host = strings.ToLower(o.Host)
		if !codeHosts[o.Host] {
			o.Host = "github"
		}
		id.Organizations = append(id.Organizations, o)
	}
	sort.Slice(id.Organizations, func(i, j int) bool { return id.Organizations[i].Login < id.Organizations[j].Login })
	repos := map[string]bool{}
	for _, r := range in.Identity.PublicRepositories {
		if !IsPublicRepoName(r.Name) || repos[r.Name] {
			continue
		}
		repos[r.Name] = true
		id.PublicRepositories = append(id.PublicRepositories, PublicRepo{Alias: in.repoKey(r.Name), Name: r.Name})
	}
	sort.Slice(id.PublicRepositories, func(i, j int) bool { return id.PublicRepositories[i].Name < id.PublicRepositories[j].Name })
	if len(id.People)+len(id.Organizations)+len(id.PublicRepositories) == 0 {
		return nil
	}
	return id
}

// PublicFromEvents adds the repositories these events show as public: a
// public scan, or a scan recorded with visibility public.
func PublicFromEvents(set map[string]bool, es []events.Event) {
	for _, e := range es {
		if e.Kind != events.KindScan || !IsPublicRepoName(e.Repo) {
			continue
		}
		if v, _ := e.Data["visibility"].(string); v == "public" || e.Source == "public scan" {
			set[e.Repo] = true
		}
	}
}

// Seen is when a person last acted, and on which code host (when the event
// says; "" otherwise).
type Seen struct {
	At   time.Time
	Host string
}

// ActorsFromEvents adds the logins of people who acted in these events.
func ActorsFromEvents(set map[string]Seen, es []events.Event) {
	for _, e := range es {
		a := strings.TrimSpace(e.Actor)
		if !IsPersonActor(a) {
			continue
		}
		s := set[a]
		if h, _ := e.Data["actor_host"].(string); codeHosts[h] {
			s.Host = h
		}
		if e.At.After(s.At) {
			s.At = e.At
		}
		set[a] = s
	}
}

// scanFailed says a scan event records a scan that failed.
func scanFailed(e events.Event) bool {
	if f, _ := e.Data["failed"].(bool); f {
		return true
	}
	return e.Data == nil && strings.Contains(e.Detail, "failed")
}

var reUserID = regexp.MustCompile(`^[A-Za-z0-9{}-]{1,64}$`)

// IdentityState is what the Store keeps for Identity between uploads: the
// people seen (by login) and the public repositories (by name).
type IdentityState struct {
	People map[string]Person `json:"people,omitempty"`
	Public map[string]bool   `json:"public,omitempty"`
	// Orgs are GitLab groups and Bitbucket workspaces of people who signed
	// in there ("host:login" → Org).
	Orgs map[string]Org `json:"orgs,omitempty"`
	// Initialized says the whole operations log was read once.
	Initialized bool `json:"initialized"`
}

// IdentityState returns what is kept.
func (s *Store) IdentityState() IdentityState {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st IdentityState
	s.read("identity", &st)
	if st.People == nil {
		st.People = map[string]Person{}
	}
	if st.Public == nil {
		st.Public = map[string]bool{}
	}
	return st
}

// SetIdentityState keeps it.
func (s *Store) SetIdentityState(st IdentityState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("identity", st)
}

// SignedIn records a person who signed in (console or `login github`), with
// their GitHub user id and name.
func (s *Store) SignedIn(p Person) {
	if !IsLogin(p.Login) {
		return
	}
	st := s.IdentityState()
	k := strings.ToLower(p.Login)
	if p.Host != "" && p.Host != "github" {
		k = p.Host + ":" + k
	}
	old := st.People[k]
	if p.GitHubID == 0 {
		p.GitHubID = old.GitHubID
	}
	if p.Name == "" {
		p.Name = old.Name
	}
	if p.Host == "" {
		p.Host = old.Host
	}
	if p.UserID == "" {
		p.UserID = old.UserID
	}
	p.LastSeen = day(time.Now())
	st.People[k] = p
	_ = s.SetIdentityState(st)
}
