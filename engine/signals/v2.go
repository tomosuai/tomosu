// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package signals

// Payload version 2: what Tomosu cloud needs to see how each install uses
// the product. Every value here is a count, a bucket, a day-precision date
// or a word from one of the closed lists below; anything else becomes
// "other" or is dropped. Nothing in this part names a file, and people and
// private repositories appear only under look-alike keys. Names are sent
// only in the identity section (details.go), while cloud.channels.identity
// is on: the logins, user ids and names of people who use the engine, their
// organizations, repository owners and public repository names. A signed-in
// upload is also joined to the Tomosu cloud account.

import (
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/events"
)

// Lifecycle is when the install reached each milestone, by day (UTC,
// "2006-01-02"), plus how many days it was used in the period and the engine
// version it was upgraded from, when that happened since the last upload.
type Lifecycle struct {
	InstalledOn         string `json:"installed_on,omitempty"`
	FirstScan           string `json:"first_scan,omitempty"`
	FirstFinding        string `json:"first_finding,omitempty"`
	FirstAccept         string `json:"first_accept,omitempty"`
	FirstFixMerged      string `json:"first_fix_merged,omitempty"`
	FirstRuntimeFinding string `json:"first_runtime_finding,omitempty"`
	FirstSignin         string `json:"first_signin,omitempty"`
	ActiveDays          int    `json:"active_days,omitempty"`
	UpgradedFrom        string `json:"upgraded_from,omitempty"`
}

// Surfaces is where the product is used: commands run, CI hosts that ran a
// scan, report formats written and code hosts published to.
type Surfaces struct {
	Commands  map[string]int `json:"commands,omitempty"`
	CI        map[string]int `json:"ci,omitempty"`
	Reports   map[string]int `json:"reports,omitempty"`
	Published map[string]int `json:"published,omitempty"`
}

// People is how many different people did something in the period. Only
// the count leaves the engine, never who they were.
type People struct {
	Active int `json:"active"`
}

// Integrations is how the install is set up, read from the running engine.
type Integrations struct {
	CodeHosts     map[string]bool `json:"code_hosts,omitempty"`
	OTelReceiving bool            `json:"otel_receiving"`
	LoadMode      string          `json:"load_mode,omitempty"`
	Drops         string          `json:"drops,omitempty"`
	CodeIndexes   int             `json:"code_indexes"`
	ModelEnabled  bool            `json:"model_enabled"`
	SignedIn      bool            `json:"signed_in"`
	ProRules      string          `json:"pro_rules,omitempty"`
	ProExpiresIn  string          `json:"pro_expires_in,omitempty"`
}

// Step is one feature's planned and applied counts.
type Step struct {
	Planned int `json:"planned,omitempty"`
	Applied int `json:"applied,omitempty"`
}

// Funnels follow the multi-step features from planning to applying.
type Funnels struct {
	AutoFix        Step `json:"auto_fix"`
	AutoContribute Step `json:"auto_contribute"`
	BulkDecide     int  `json:"bulk_decide,omitempty"`
	PRISignup      Step `json:"pri_signup"`
}

// Performance is how long scans took and how big they were, in buckets.
type Performance struct {
	ScanSeconds     map[string]int `json:"scan_seconds,omitempty"`
	FilesScanned    map[string]int `json:"files_scanned,omitempty"`
	FindingsPerScan map[string]int `json:"findings_per_scan,omitempty"`
}

// Closed lists for version 2.
var (
	// commands are the engine's own CLI commands.
	commands = wordSet("rules", "run", "scan", "index", "config", "explain", "fix", "graph", "ui", "memory", "publish",
		"digest", "contrib", "audit", "unlock-link", "keys", "cloud", "signals", "health", "runtime", "connect",
		"disconnect", "login", "logout", "auth", "mcp", "lsp", "serve", "doctor")
	codeHosts   = wordSet("github", "gitlab", "bitbucket")
	ciHosts     = wordSet("github", "gitlab", "bitbucket", "other")
	formats     = wordSet("text", "json", "sarif", "gitlab", "pdf")
	languages   = wordSet("python", "go", "javascript", "typescript", "java", "rust")
	errorCodes  = wordSet("upload_failed", "scan_failed", "index_failed", "pr_open_failed")
	teaserSteps = wordSet("opened", "signup")
	loadModes   = wordSet("normal", "reduced", "protective")
	proStates   = wordSet("none", "active", "expired", "not-entitled")
	// impactBuckets are the change in the paired runtime signal after a fix.
	impactBuckets = wordSet("-50% or more", "-20% to -50%", "-5% to -20%", "no change", "worse")
	// frameworks are the libraries the rules care about.
	frameworks = wordSet("fastapi", "flask", "django", "starlette", "requests", "httpx", "aiohttp", "urllib3",
		"sqlalchemy", "psycopg2", "psycopg", "asyncpg", "redis", "celery", "kafka-python", "confluent-kafka",
		"pika", "boto3", "grpcio", "openai", "anthropic", "google-generativeai", "langchain", "pydantic")

	// A counter kept by the Store: cmd.<command>, err.<code> or
	// teaser.<page>.<opened|signup>.
	reCounter = regexp.MustCompile(`^(?:cmd\.[a-z][a-z0-9-]{0,30}|err\.[a-z_]{1,30}|teaser\.[a-z][a-z0-9-]{0,30}\.[a-z]{1,10})$`)
	reVersion = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,40}$`)
)

// addCounters sorts the Store's counters into their groups: commands,
// errors and teasers; page and feature use stays in Usage, and the features
// that are steps of a funnel are also counted there.
func (p *Payload) addCounters(u map[string]int) {
	for k, n := range u {
		switch {
		case strings.HasPrefix(k, "cmd."):
			bump(&p.Surfaces.Commands, word(commands, strings.TrimPrefix(k, "cmd.")), n)
		case strings.HasPrefix(k, "err."):
			bump(&p.Errors, word(errorCodes, strings.TrimPrefix(k, "err.")), n)
		case strings.HasPrefix(k, "teaser."):
			rest := strings.TrimPrefix(k, "teaser.")
			i := strings.LastIndex(rest, ".")
			if i <= 0 || !rePageSeg.MatchString(rest[:i]) || !teaserSteps[rest[i+1:]] || n <= 0 {
				continue
			}
			if p.Teasers == nil {
				p.Teasers = map[string]map[string]int{}
			}
			if p.Teasers[rest[:i]] == nil {
				p.Teasers[rest[:i]] = map[string]int{}
			}
			p.Teasers[rest[:i]][rest[i+1:]] += n
		}
	}
	f := &p.Funnels
	f.AutoFix = Step{Planned: u["feature.auto-fix"], Applied: u["feature.auto-fix-apply"]}
	f.AutoContribute = Step{Planned: u["feature.auto-contribute"], Applied: u["feature.auto-contribute-apply"]}
	f.BulkDecide = u["feature.bulk-decide"]
	f.PRISignup = Step{Planned: u["page.pri"], Applied: u["feature.pri-sign-up"]}
}

var rePageSeg = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// addScan adds a scan's CI host, report format and size to the payload.
func (p *Payload) addScan(e events.Event) {
	if h, _ := e.Data["ci"].(string); h != "" {
		bump(&p.Surfaces.CI, word(ciHosts, h), 1)
	}
	if f, _ := e.Data["format"].(string); f != "" {
		bump(&p.Surfaces.Reports, word(formats, f), 1)
	}
	if pdf, _ := e.Data["pdf"].(bool); pdf {
		bump(&p.Surfaces.Reports, "pdf", 1)
	}
	if ms, ok := e.Data["duration_ms"].(float64); ok && ms >= 0 {
		bump(&p.Performance.ScanSeconds, secondsBucket(ms/1000), 1)
	}
	if n, ok := e.Data["files"].(float64); ok && n >= 0 {
		bump(&p.Performance.FilesScanned, filesBucket(int(n)), 1)
	}
	bump(&p.Performance.FindingsPerScan, sizeBucket(e.Count), 1)
}

func secondsBucket(s float64) string {
	switch {
	case s < 10:
		return "<10s"
	case s < 60:
		return "10-60s"
	case s < 300:
		return "1-5m"
	}
	return "5m+"
}

func filesBucket(n int) string {
	switch {
	case n < 100:
		return "<100"
	case n < 1000:
		return "100-999"
	case n < 10000:
		return "1000-9999"
	}
	return "10000+"
}

// DropsBucket is how much telemetry the engine dropped under load.
func DropsBucket(n uint64) string {
	switch {
	case n == 0:
		return "0"
	case n < 1000:
		return "<1k"
	case n < 100000:
		return "1k-100k"
	}
	return "100k+"
}

// ExpiresInBucket is how long until the Pro rules expire.
func ExpiresInBucket(d time.Duration) string {
	switch {
	case d <= 0:
		return "expired"
	case d < 7*24*time.Hour:
		return "<7d"
	case d < 30*24*time.Hour:
		return "7-30d"
	}
	return "30d+"
}

// CleanIntegrations keeps only closed words in an Integrations.
func CleanIntegrations(i Integrations) *Integrations {
	hosts := map[string]bool{}
	for h, on := range i.CodeHosts {
		if codeHosts[h] {
			hosts[h] = on
		}
	}
	i.CodeHosts = hosts
	if i.LoadMode != "" {
		i.LoadMode = word(loadModes, i.LoadMode)
	}
	if i.ProRules != "" {
		i.ProRules = word(proStates, i.ProRules)
	}
	if i.ProExpiresIn != "" {
		i.ProExpiresIn = word(wordSet("expired", "<7d", "7-30d", "30d+"), i.ProExpiresIn)
	}
	if i.Drops != "" {
		i.Drops = word(wordSet("0", "<1k", "1k-100k", "100k+"), i.Drops)
	}
	return &i
}

// frameworksOf keeps the known frameworks of a scan event, sorted.
func frameworksOf(v any) []string {
	var out []string
	add := func(s string) {
		s = strings.ToLower(s)
		if frameworks[s] {
			out = append(out, s)
		}
	}
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				add(s)
			}
		}
	case []string:
		for _, s := range x {
			add(s)
		}
	}
	sort.Strings(out)
	return compact(out)
}

func compact(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// Frameworks picks, from a repository's dependencies, the known frameworks
// (the closed list), for a scan event.
func Frameworks(deps []string) []string { return frameworksOf(deps) }

// people counts the different people who acted in these events (never who).
func people(es []events.Event) int {
	seen := map[string]bool{}
	for _, e := range es {
		if e.Actor == "" || strings.HasPrefix(e.Actor, "agent") {
			continue
		}
		seen[strings.ToLower(e.Actor)] = true
	}
	return len(seen)
}

// activeDays sets the number of days with any recorded activity.
func activeDays(l *Lifecycle, es []events.Event) *Lifecycle {
	if l == nil {
		return nil
	}
	days := map[string]bool{}
	for _, e := range es {
		days[day(e.At)] = true
	}
	c := *l
	c.ActiveDays = len(days)
	return &c
}

func shares(c map[string]int) map[string]float64 {
	total := 0
	for _, n := range c {
		total += n
	}
	if total == 0 {
		return nil
	}
	out := map[string]float64{}
	for k, n := range c {
		out[k] = float64(int(float64(n)/float64(total)*1000+0.5)) / 1000
	}
	return out
}

func day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// Milestones fills the lifecycle's first-time dates from events (only
// dates not set yet change), and the sign-in date when signedIn.
func Milestones(l *Lifecycle, es []events.Event, signedIn bool, now time.Time) {
	set := func(f *string, t time.Time) {
		if *f == "" || day(t) < *f {
			*f = day(t)
		}
	}
	for _, e := range es {
		if l.InstalledOn == "" || day(e.At) < l.InstalledOn {
			l.InstalledOn = day(e.At)
		}
		switch e.Kind {
		case events.KindScan:
			set(&l.FirstScan, e.At)
			if e.Count > 0 {
				set(&l.FirstFinding, e.At)
			}
		case events.KindFindings:
			if e.Count > 0 {
				set(&l.FirstFinding, e.At)
			}
		case events.KindReaction:
			if e.Label == "accepted" {
				set(&l.FirstAccept, e.At)
			}
		case events.KindFixPR:
			if e.Label == "merged" {
				set(&l.FirstFixMerged, e.At)
			}
		case events.KindSignals:
			if e.Count > 0 {
				set(&l.FirstRuntimeFinding, e.At)
			}
		}
	}
	if l.InstalledOn == "" {
		l.InstalledOn = day(now)
	}
	if signedIn && l.FirstSignin == "" {
		l.FirstSignin = day(now)
	}
}

// LifecycleState is what the Store keeps between uploads.
type LifecycleState struct {
	Lifecycle
	// Initialized says the dates were filled from the whole operations log once.
	Initialized bool `json:"initialized"`
	// SentVersion is the engine version of the last confirmed upload.
	SentVersion string `json:"sent_version,omitempty"`
}

// Lifecycle returns the kept lifecycle.
func (s *Store) Lifecycle() LifecycleState {
	s.mu.Lock()
	defer s.mu.Unlock()
	var l LifecycleState
	s.read("lifecycle", &l)
	return l
}

// SetLifecycle keeps the lifecycle.
func (s *Store) SetLifecycle(l LifecycleState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("lifecycle", l)
}

// Sent records the engine version a confirmed upload carried, so the next
// upload after an upgrade says which version it came from.
func (s *Store) Sent(version string) {
	if version == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var l LifecycleState
	s.read("lifecycle", &l)
	l.SentVersion = version
	_ = s.write("lifecycle", l)
}

// Upgraded is the version an upgrade came from, or "" when none.
func Upgraded(sent, now string) string {
	if sent == "" || now == "" || sent == now || !reVersion.MatchString(sent) {
		return ""
	}
	return sent
}
