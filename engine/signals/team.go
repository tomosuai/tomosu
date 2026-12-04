// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package signals

// Additions for the v1 admin page: a repository key shared by a whole team,
// the owner organization of every repository, the PRI handle, people's keys
// across GitHub, GitLab and Bitbucket, and what each person did.

import (
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/pri"
)

// PersonActivity is what one person did in the period, under their key
// (Identity maps the key to the person while cloud.channels.identity is on).
type PersonActivity struct {
	Key           string         `json:"key"`
	Scans         int            `json:"scans,omitempty"`
	Accepted      int            `json:"accepted,omitempty"`
	Rejected      int            `json:"rejected,omitempty"`
	Reasons       map[string]int `json:"reject_reasons,omitempty"`
	FixPRs        int            `json:"fix_prs_opened,omitempty"`
	Contributions int            `json:"contributions,omitempty"`
	Settings      int            `json:"settings_changed,omitempty"`
	SignIns       int            `json:"sign_ins,omitempty"`
	Pages         map[string]int `json:"pages,omitempty"`
	Commands      map[string]int `json:"commands,omitempty"`
	ActiveDays    []string       `json:"active_days,omitempty"`
}

// MaxPeopleActivity bounds people_activity per upload.
const MaxPeopleActivity = 200

// RepoSlug turns what the engine knows a repository by (owner/name, an
// https remote or an ssh remote) into "owner/name" (or "group/sub/name" on
// GitLab), or "" when it is not one of those.
func RepoSlug(repo string) string {
	r := strings.TrimSpace(repo)
	// A folder on disk is not a repository name.
	if strings.HasPrefix(r, "/") || strings.HasPrefix(r, ".") || strings.HasPrefix(r, "~") || strings.Contains(r, "\\") {
		return ""
	}
	switch {
	case strings.Contains(r, "://"):
		r = r[strings.Index(r, "://")+3:]
		if i := strings.Index(r, "/"); i >= 0 {
			r = r[i+1:]
		} else {
			return ""
		}
	case strings.HasPrefix(r, "git@") || (strings.Contains(r, "@") && strings.Contains(r, ":")):
		if i := strings.Index(r, ":"); i >= 0 {
			r = r[i+1:]
		}
	}
	r = strings.TrimSuffix(strings.Trim(r, "/"), ".git")
	parts := strings.Split(r, "/")
	if len(parts) < 2 || len(parts) > 4 {
		return ""
	}
	for _, p := range parts {
		if !reSlugPart.MatchString(p) {
			return ""
		}
	}
	return r
}

// OwnerOf is the organization or account a repository belongs to (the
// first part of its slug), or "".
func OwnerOf(repo string) string {
	s := RepoSlug(repo)
	if s == "" {
		return ""
	}
	o, _, _ := strings.Cut(s, "/")
	if !IsLogin(o) {
		return ""
	}
	return o
}

// teamKey is a repository's key made with the team's secret (from the Tomosu
// cloud account), so the same repository gets the same key on every computer
// of the team. It cannot be turned back into the name. "" without the secret.
func (in Input) teamKey(repo string) string {
	if len(in.TeamSalt) == 0 || repo == "" {
		return ""
	}
	name := RepoSlug(repo)
	if name == "" {
		name = repo
	}
	return Alias(in.TeamSalt, "repository", strings.ToLower(name))
}

// priHandle is the handle PRI scores carry for this repository, so a score
// can be matched to its repository.
func (in Input) priHandle(repo string) string {
	if repo == "" || len(in.Salt) == 0 {
		return ""
	}
	return pri.Handle(in.Salt, pri.KindRepo, repo)
}

// PersonKey is a person's key: their GitHub login (as before), or
// "gitlab:login" / "bitbucket:login" for people from those hosts.
func PersonKey(salt []byte, host, login string) string {
	l := strings.ToLower(login)
	if host != "" && host != "github" {
		l = host + ":" + l
	}
	return Alias(salt, "person", l)
}

// actorHost is the code host of the person behind an event: recorded on the
// event, else what Identity knows about the login, else GitHub.
func (in Input) actorHost(e events.Event) string {
	if h, _ := e.Data["actor_host"].(string); codeHosts[h] {
		return h
	}
	if h := in.PersonHost[strings.ToLower(e.Actor)]; codeHosts[h] {
		return h
	}
	return "github"
}

// IsPersonActor says an event's actor is a person (not the engine, an agent
// or a key without a person).
func IsPersonActor(a string) bool {
	a = strings.TrimSpace(a)
	return a != "" && !strings.HasPrefix(a, "agent") && !notPeople[strings.ToLower(a)] && IsLogin(a)
}

var (
	reSlugPart = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	reCmd      = regexp.MustCompile(`^cmd\.[a-z][a-z0-9-]{0,30}$`)
	// reWho is a per-person counter (WhoCounter).
	reWho = regexp.MustCompile(`^who:(?:github|gitlab|bitbucket):[A-Za-z0-9][A-Za-z0-9._-]{0,38}:(?:(?:page|feature)\.[a-z0-9-]{1,40}|cmd\.[a-z][a-z0-9-]{0,30})$`)
)

var notPeople = wordSet("ui", "cli", "run", "api", "seed", "system", "engine", "mcp", "lsp", "scan", "ci")

// addPeopleActivity counts what each person did, from the events' actors and
// the per-person page and command counters.
func (p *Payload) addPeopleActivity(in Input) {
	if len(in.Salt) == 0 {
		return
	}
	acts := map[string]*PersonActivity{}
	days := map[string]map[string]bool{}
	get := func(key string) *PersonActivity {
		a := acts[key]
		if a == nil {
			if len(acts) >= MaxPeopleActivity {
				return nil
			}
			a = &PersonActivity{Key: key}
			acts[key] = a
			days[key] = map[string]bool{}
		}
		return a
	}
	for _, e := range in.Events {
		if !IsPersonActor(e.Actor) {
			continue
		}
		a := get(PersonKey(in.Salt, in.actorHost(e), e.Actor))
		if a == nil {
			continue
		}
		counted := true
		switch e.Kind {
		case events.KindScan:
			a.Scans++
		case events.KindReaction:
			switch e.Label {
			case "accepted":
				a.Accepted++
			case "rejected":
				a.Rejected++
				bump(&a.Reasons, word(reasons, e.Detail), 1)
			}
		case events.KindFixPR:
			if e.Label == "opened" {
				a.FixPRs++
			}
		case events.KindContribution:
			a.Contributions++
		case events.KindSetting:
			a.Settings++
		case events.KindAccess:
			if strings.Contains(strings.ToLower(e.Label+" "+e.Detail), "sign") {
				a.SignIns++
			}
		default:
			counted = false
		}
		if counted && !e.At.IsZero() {
			days[a.Key][day(e.At)] = true
		}
	}
	for k, n := range in.Usage {
		host, login, name, ok := whoCounter(k)
		if !ok || n <= 0 {
			continue
		}
		a := get(PersonKey(in.Salt, host, login))
		if a == nil {
			continue
		}
		switch {
		case strings.HasPrefix(name, "cmd."):
			bump(&a.Commands, word(commands, strings.TrimPrefix(name, "cmd.")), n)
		default:
			bump(&a.Pages, name, n)
		}
	}
	for _, a := range acts {
		for d := range days[a.Key] {
			a.ActiveDays = append(a.ActiveDays, d)
		}
		sort.Strings(a.ActiveDays)
		p.PeopleActivity = append(p.PeopleActivity, *a)
	}
	sort.Slice(p.PeopleActivity, func(i, j int) bool { return p.PeopleActivity[i].Key < p.PeopleActivity[j].Key })
}

// WhoCounter is the Store counter for one person's page, feature or command
// use: "who:<host>:<login>:<name>". It stays on this machine; uploads carry
// it under the person's key only.
func WhoCounter(host, login, name string) string {
	if !codeHosts[host] || !IsLogin(login) || (!rePage.MatchString(name) && !strings.HasPrefix(name, "cmd.")) {
		return ""
	}
	return "who:" + host + ":" + login + ":" + name
}

func whoCounter(k string) (host, login, name string, ok bool) {
	if !strings.HasPrefix(k, "who:") {
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(k, "who:"), ":", 3)
	if len(parts) != 3 || !codeHosts[parts[0]] || !IsLogin(parts[1]) {
		return
	}
	if !rePage.MatchString(parts[2]) && !reCmd.MatchString(parts[2]) {
		return
	}
	return parts[0], parts[1], parts[2], true
}

// TeamState is the team's secret, kept after it was first received so the
// keys stay the same after signing out.
type TeamState struct {
	Salt []byte    `json:"salt,omitempty"`
	At   time.Time `json:"at,omitempty"`
}

// TeamSalt returns the team's secret, or nil.
func (s *Store) TeamSalt() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	var t TeamState
	s.read("team", &t)
	return t.Salt
}

// SetTeamSalt keeps the team's secret (at least 16 bytes).
func (s *Store) SetTeamSalt(b []byte) error {
	if len(b) < 16 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("team", TeamState{Salt: b, At: time.Now().UTC()})
}

// RuntimeBaseline is what the last upload's runtime counters were, so the
// next upload sends what changed since then.
type RuntimeBaseline struct {
	Received uint64 `json:"received"`
	Accepted uint64 `json:"accepted"`
	Dropped  uint64 `json:"dropped"`
	Spans    uint64 `json:"spans"`
}

// RuntimeBaseline returns it (zero before the first upload).
func (s *Store) RuntimeBaseline() RuntimeBaseline {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b RuntimeBaseline
	s.read("runtime", &b)
	return b
}

// SetRuntimeBaseline keeps it.
func (s *Store) SetRuntimeBaseline(b RuntimeBaseline) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("runtime", b)
}

// Since makes the totals into the change since the baseline. A counter
// lower than its baseline means the engine restarted: its total is the change.
func (b RuntimeBaseline) Since(r RuntimeStats) RuntimeStats {
	d := func(cur, base uint64) uint64 {
		if cur < base {
			return cur
		}
		return cur - base
	}
	restarted := r.ItemsReceived < b.Received
	if restarted {
		b = RuntimeBaseline{}
	}
	r.ItemsReceived = d(r.ItemsReceived, b.Received)
	r.ItemsAccepted = d(r.ItemsAccepted, b.Accepted)
	r.ItemsDropped = d(r.ItemsDropped, b.Dropped)
	r.Spans = d(r.Spans, b.Spans)
	r.Counters = CountersSinceLastUpload
	return r
}

// CountersSinceLastUpload marks runtime counters that are the change since
// the last confirmed upload (not running totals).
const CountersSinceLastUpload = "since-last-upload"

// AddOrgs records the groups (GitLab) or workspaces (Bitbucket) a person who
// signed in there can push to, for the identity section.
func (s *Store) AddOrgs(host string, logins []string) {
	if host != "gitlab" && host != "bitbucket" {
		return
	}
	st := s.IdentityState()
	if st.Orgs == nil {
		st.Orgs = map[string]Org{}
	}
	for _, l := range logins {
		if IsLogin(l) && len(st.Orgs) < 200 {
			st.Orgs[host+":"+strings.ToLower(l)] = Org{Login: l, Type: "Organization", Host: host}
		}
	}
	_ = s.SetIdentityState(st)
}

// ForgeOrgs returns them.
func (s *Store) ForgeOrgs() []Org {
	st := s.IdentityState()
	out := make([]Org, 0, len(st.Orgs))
	for _, o := range st.Orgs {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host+out[i].Login < out[j].Host+out[j].Login })
	return out
}

// targetRepos are the repositories the events name.
func targetRepos(es []events.Event) []string {
	var out []string
	for _, e := range es {
		if e.Repo != "" {
			out = append(out, e.Repo)
		}
	}
	return out
}

// addRepoOwners names, in Identity, the organization of every repository the
// payload mentions (events and findings), keyed by the repository's keys.
// Only while cloud.channels.identity is on.
func (p *Payload) addRepoOwners(in Input, repos []string) {
	if in.Identity == nil {
		return
	}
	for _, f := range in.Findings {
		if f.Repo != "" {
			repos = append(repos, f.Repo)
		}
	}
	seen := map[string]bool{}
	var owners []RepoOwner
	for _, r := range repos {
		k := in.repoKey(r)
		if seen[k] {
			continue
		}
		seen[k] = true
		o := OwnerOf(r)
		if o == "" {
			continue
		}
		owners = append(owners, RepoOwner{RepoKey: k, TeamKey: in.teamKey(r), Owner: o, Host: hostOfRepo(r)})
	}
	if len(owners) == 0 {
		return
	}
	sort.Slice(owners, func(i, j int) bool { return owners[i].RepoKey < owners[j].RepoKey })
	if p.Identity == nil {
		p.Identity = &Identity{}
	}
	p.Identity.RepoOwners = owners
}

// hostOfRepo is the code host a repository's remote names, or "" when it
// does not say (a plain owner/name).
func hostOfRepo(repo string) string {
	r := strings.ToLower(repo)
	if !strings.Contains(r, "://") && !strings.Contains(r, "@") {
		return ""
	}
	r, _, _ = strings.Cut(strings.TrimPrefix(r[strings.IndexAny(r, ":@")+1:], "//"), "/")
	switch {
	case strings.Contains(r, "github"):
		return "github"
	case strings.Contains(r, "gitlab"):
		return "gitlab"
	case strings.Contains(r, "bitbucket"):
		return "bitbucket"
	}
	return ""
}
