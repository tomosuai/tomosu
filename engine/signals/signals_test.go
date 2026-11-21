package signals

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/events"
)

// Whatever the operations log holds, a payload carries no code, paths, real
// names, personal data, secrets or free text (CLAUDE.md §9).
func TestPayloadHoldsNothingForbidden(t *testing.T) {
	forbidden := []string{"acme", "payments-secret", "billing-api", "jane", "@", "app/payments.py", "def charge",
		"sk-live", "https://", "my own words", "internal-check", "Retry repeats payments", "/srv/", "prod-eu", "hunter2"}
	evs := []events.Event{
		{ID: 1, At: time.Now(), Kind: events.KindScan, Repo: "acme/payments-secret", Source: "cli", Count: 3, Data: map[string]any{
			"by_check":    map[string]any{"22.retry-repeats-one-time-action": 2.0, "acme.internal-check": 1.0},
			"by_category": map[string]any{"22": 2.0, "acme": 1.0}, "by_service": map[string]any{"billing-api": 3.0},
			"by_route": map[string]any{"rule-fix": 2.0, "def charge(x)": 1.0}, "by_severity": map[string]any{"high": 3.0}}},
		{ID: 2, At: time.Now(), Kind: events.KindReaction, Repo: "acme/payments-secret", Service: "billing-api", Env: "prod-eu",
			CheckID: "22.retry-repeats-one-time-action", Category: "22", Label: "rejected", Detail: "my own words about jane@acme.com",
			Actor: "jane.doe", Data: map[string]any{"file": "app/payments.py", "title": "Retry repeats payments", "route": "rule-fix", "finding_id": "f-1"}},
		{ID: 3, At: time.Now(), Kind: events.KindReaction, CheckID: "acme.internal-check", Label: "accepted", Actor: "agent:bot",
			Data: map[string]any{"fix_source": "template", "time_to_fix_hours": 5.0, "file": "/srv/app/x.py"}},
		{ID: 4, At: time.Now(), Kind: events.KindFixPR, Label: "merged", Repo: "acme/payments-secret", CheckID: "22.retry-repeats-one-time-action",
			Detail: "https://github.com/acme/payments-secret/pull/9", Actor: "jane", Data: map[string]any{"url": "https://github.com/acme/x/pull/9", "fix_source": "ai-draft", "hours_to_merge": 3.0}},
		{ID: 5, At: time.Now(), Kind: events.KindModelRun, Repo: "acme/payments-secret", Label: "anthropic", Data: map[string]any{"requests": 4.0, "stopped": "def charge sk-live-123", "tokens_estimate": 900.0}},
		{ID: 6, At: time.Now(), Kind: events.KindSetting, Detail: "llm.api_key", Data: map[string]any{"from": "sk-live-1", "to": "hunter2"}},
		{ID: 7, At: time.Now(), Kind: events.KindSetting, Detail: "acme secret setting"},
		{ID: 8, At: time.Now(), Kind: events.KindContribution, Label: "candidate-rule", Detail: "jane@acme.com sent acme/payments-secret"},
		{ID: 9, At: time.Now(), Kind: events.KindAccess, Detail: "jane signed in", Actor: "jane"},
	}
	p := Build(Input{InstallID: "inst-1", Salt: []byte("0123456789abcdef"), Events: evs,
		Known:        func(id string) bool { return id == "22.retry-repeats-one-time-action" },
		SettingNames: map[string]bool{"llm.api_key": true},
		Usage:        map[string]int{"page.findings": 3, "page.acme-secret/../x": 1, "feature.auto-fix": 1},
		Setup:        []SetupCheck{{Name: "Code indexes", Status: "ok"}}})
	b, _ := json.Marshal(p)
	out := strings.ToLower(string(b))
	for _, bad := range forbidden {
		if strings.Contains(out, strings.ToLower(bad)) {
			t.Errorf("payload holds %q:\n%s", bad, b)
		}
	}
	// What it should hold.
	if len(p.Rules) != 2 || p.Scans.Scans != 1 || p.Fixes.Merged["ai-draft"] != 1 || p.Agent.Counts["requests"] != 4 || p.Usage["page.findings"] != 3 {
		t.Fatalf("payload: %s", b)
	}
	for _, r := range p.Rules {
		switch r.CheckID {
		case "22.retry-repeats-one-time-action":
			if r.Rejected != 1 || r.Reasons["other"] != 1 || r.Merged != 1 || r.Shown != 2 {
				t.Errorf("catalogue rule: %+v", r)
			}
		case "custom":
			if r.Accepted != 1 || r.ByAgent != 1 || r.FixSources["template"] != 1 {
				t.Errorf("a customer's own rule is counted as custom: %+v", r)
			}
		default:
			t.Errorf("unexpected rule id %q", r.CheckID)
		}
	}
	if p.Settings["llm.api_key"] != 1 || p.Settings["other"] != 1 {
		t.Errorf("setting names only: %+v", p.Settings)
	}
	if len(p.Targets) != 2 {
		t.Fatalf("a repository and a service under look-alike names: %+v", p.Targets)
	}
}

func TestAliasIsStableReadableAndSalted(t *testing.T) {
	a := Alias([]byte("salt-one-0123456"), "repository", "acme/payments")
	if a != Alias([]byte("salt-one-0123456"), "repository", "acme/payments") || !strings.HasPrefix(a, "repo-") || strings.Count(a, "-") != 3 {
		t.Fatalf("alias: %q", a)
	}
	if a == Alias([]byte("salt-two-0123456"), "repository", "acme/payments") {
		t.Error("another install gives another alias")
	}
	if s := Alias([]byte("salt-one-0123456"), "service", "acme/payments"); !strings.HasPrefix(s, "svc-") {
		t.Errorf("service alias: %q", s)
	}
}

func TestStoreAdvancesAndKeepsNewUse(t *testing.T) {
	s := OpenStore(t.TempDir())
	s.Use("page.findings")
	s.Use("page.findings")
	s.Use("not a page")
	sent := s.Usage()
	s.Use("page.findings") // after the payload was built
	if err := s.Advance(9, time.Now(), sent); err != nil {
		t.Fatal(err)
	}
	if c := s.Cursor(); c.LastID != 9 || c.Sent != 1 {
		t.Fatalf("cursor: %+v", c)
	}
	if u := s.Usage(); u["page.findings"] != 1 || len(u) != 1 {
		t.Fatalf("use counted after the payload stays: %+v", u)
	}
}

func TestPayloadCarriesTheEngineID(t *testing.T) {
	p := Build(Input{InstallID: "sys-1", EngineID: "0123456789abcdef0123456789abcdef", Salt: []byte("0123456789abcdef")})
	if p.EngineID != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("engine id lost: %q", p.EngineID)
	}
	b, _ := json.Marshal(Build(Input{InstallID: "sys-1", Salt: []byte("0123456789abcdef")}))
	if strings.Contains(string(b), "engine_id") {
		t.Fatalf("an engine without an id sends no engine_id field: %s", b)
	}
}

// Version 2 groups carry only counts, buckets, day dates and closed words:
// whatever the operations log or the counters hold, nothing else leaks.
func TestVersion2HoldsOnlyClosedWords(t *testing.T) {
	at := time.Date(2026, 11, 20, 15, 4, 5, 0, time.UTC)
	evs := []events.Event{
		{ID: 1, At: at, Kind: events.KindScan, Repo: "acme/secret-repo", Source: "cli", Count: 12, Actor: "jane", Data: map[string]any{
			"duration_ms": 42000.0, "files": 350.0, "format": "sarif", "pdf": true, "ci": "github",
			"language": "python", "frameworks": []any{"fastapi", "httpx", "acme-internal-lib", "FastAPI"}}},
		{ID: 2, At: at, Kind: events.KindScan, Repo: "acme/secret-repo", Source: "cli", Count: 0, Data: map[string]any{
			"format": "acme format", "ci": "jenkins at acme.example.com", "language": "acme-lang"}},
		{ID: 3, At: at.Add(24 * time.Hour), Kind: events.KindReaction, CheckID: "22.x", Label: "accepted", Actor: "bob",
			Data: map[string]any{"impact": "-50% or more"}},
		{ID: 4, At: at.Add(24 * time.Hour), Kind: events.KindReaction, CheckID: "22.x", Label: "accepted", Actor: "agent:bot",
			Data: map[string]any{"impact": "a lot better for jane@acme.com"}},
		{ID: 5, At: at, Kind: events.KindPublish, Label: "github", Detail: "https://github.com/acme/secret-repo/pull/1"},
		{ID: 6, At: at, Kind: events.KindPublish, Label: "acme-forge"},
	}
	l := &Lifecycle{}
	Milestones(l, evs, true, at.Add(48*time.Hour))
	p := Build(Input{InstallID: "inst-1", Salt: []byte("0123456789abcdef"), Events: evs, Lifecycle: l,
		Integrations: CleanIntegrations(Integrations{CodeHosts: map[string]bool{"github": true, "acme.git": true}, LoadMode: "acme mode",
			Drops: DropsBucket(5), ProRules: "active", ProExpiresIn: ExpiresInBucket(10 * 24 * time.Hour)}),
		Usage: map[string]int{"cmd.scan": 2, "cmd.acme": 1, "err.scan_failed": 1, "err.acme_secret": 1,
			"teaser.dashboard.opened": 2, "teaser.dashboard.signup": 1, "teaser.dashboard.acme": 4, "teaser.Bad Page.opened": 1,
			"feature.auto-fix": 3, "feature.auto-fix-apply": 1, "page.pri": 2, "feature.pri-sign-up": 1}})
	b, _ := json.Marshal(p)
	out := strings.ToLower(string(b))
	// (Scan times are in scan_log to the minute since the detailed sections.)
	for _, bad := range []string{"acme", "jane", "bob", "@", "secret-repo", "jenkins", "https://"} {
		if strings.Contains(out, bad) {
			t.Errorf("payload holds %q:\n%s", bad, b)
		}
	}
	if p.PayloadVersion != 2 {
		t.Errorf("payload_version %d", p.PayloadVersion)
	}
	if p.Lifecycle == nil || p.Lifecycle.InstalledOn != "2026-11-20" || p.Lifecycle.FirstScan != "2026-11-20" || p.Lifecycle.FirstFinding != "2026-11-20" ||
		p.Lifecycle.FirstAccept != "2026-11-21" || p.Lifecycle.FirstSignin != "2026-11-22" || p.Lifecycle.ActiveDays != 2 {
		t.Errorf("lifecycle: %+v", p.Lifecycle)
	}
	s := p.Surfaces
	if s.CI["github"] != 1 || s.CI["other"] != 1 || s.Reports["sarif"] != 1 || s.Reports["pdf"] != 1 || s.Reports["other"] != 1 ||
		s.Commands["scan"] != 2 || s.Commands["other"] != 1 || s.Published["github"] != 1 || s.Published["other"] != 1 {
		t.Errorf("surfaces: %+v", s)
	}
	if p.People.Active != 2 {
		t.Errorf("people: %+v (an agent is not a person)", p.People)
	}
	if p.Errors["scan_failed"] != 1 || p.Errors["other"] != 1 {
		t.Errorf("errors: %v", p.Errors)
	}
	if p.Teasers["dashboard"]["opened"] != 2 || p.Teasers["dashboard"]["signup"] != 1 || len(p.Teasers) != 1 || len(p.Teasers["dashboard"]) != 2 {
		t.Errorf("teasers: %v", p.Teasers)
	}
	if p.Funnels.AutoFix != (Step{Planned: 3, Applied: 1}) || p.Funnels.PRISignup != (Step{Planned: 2, Applied: 1}) {
		t.Errorf("funnels: %+v", p.Funnels)
	}
	if p.Performance.ScanSeconds["10-60s"] != 1 || p.Performance.FilesScanned["100-999"] != 1 || p.Performance.FindingsPerScan["10-49"] != 1 {
		t.Errorf("performance: %+v", p.Performance)
	}
	if p.ImpactCounts["-50% or more"] != 1 || p.ImpactCounts["other"] != 1 || p.Impact["-50% or more"] != 0.5 {
		t.Errorf("impact: %v %v", p.ImpactCounts, p.Impact)
	}
	if len(p.Targets) != 1 || p.Targets[0].Language != "python" || strings.Join(p.Targets[0].Frameworks, ",") != "fastapi,httpx" {
		t.Errorf("target context: %+v", p.Targets)
	}
	i := p.Integrations
	if i == nil || !i.CodeHosts["github"] || len(i.CodeHosts) != 1 || i.LoadMode != "other" || i.Drops != "<1k" || i.ProExpiresIn != "7-30d" {
		t.Errorf("integrations: %+v", i)
	}
}

// The version an upgrade came from is sent once, and only when it looks
// like a version.
func TestUpgradedFrom(t *testing.T) {
	if Upgraded("", "1.2.0") != "" || Upgraded("1.2.0", "1.2.0") != "" || Upgraded("1.1.0", "1.2.0") != "1.1.0" || Upgraded("bad version!", "1.2.0") != "" {
		t.Error("Upgraded")
	}
}

// Runtime signals are snapshots: the payload carries the latest one, not
// the sum of every snapshot in the period.
func TestRuntimeSignalsAreTheLatestSnapshot(t *testing.T) {
	at := time.Now()
	evs := []events.Event{
		{ID: 1, At: at, Kind: events.KindSignals, Count: 5},
		{ID: 2, At: at.Add(time.Minute), Kind: events.KindSignals, Count: 7},
		{ID: 3, At: at.Add(2 * time.Minute), Kind: events.KindSignals, Count: 3},
		{ID: 4, At: at, Kind: events.KindSignals, Data: map[string]any{"by_signal": map[string]any{"R11.retry-amplification": 2.0}}},
		{ID: 5, At: at.Add(time.Minute), Kind: events.KindSignals, Data: map[string]any{"by_signal": map[string]any{"R11.retry-amplification": 1.0, "R02.p99-latency": 4.0}}},
	}
	p := Build(Input{InstallID: "inst-1", Salt: []byte("0123456789abcdef"), Events: evs})
	if p.Runtime["active"] != 3 || p.Runtime["R11.retry-amplification"] != 1 || p.Runtime["R02.p99-latency"] != 4 {
		t.Errorf("runtime signals: %v", p.Runtime)
	}
	p = Build(Input{InstallID: "inst-1", Salt: []byte("0123456789abcdef"), Events: []events.Event{evs[0], {ID: 9, At: at.Add(time.Hour), Kind: events.KindSignals, Count: 0}}})
	if _, ok := p.Runtime["active"]; ok {
		t.Errorf("nothing active at the end of the period: %v", p.Runtime)
	}
}

// The detailed sections: every scan, the findings, runtime, rules and graph,
// with people and repositories under look-alike names; real names only in
// Identity, and only when it is given (cloud.channels.identity on).
func TestDetailedSectionsAndIdentity(t *testing.T) {
	salt := []byte("0123456789abcdef")
	at := time.Date(2026, 11, 20, 15, 4, 5, 0, time.UTC)
	evs := []events.Event{
		{ID: 1, At: at, Kind: events.KindScan, Repo: "giri/public-demo", Source: "public scan", Actor: "giri", Count: 4, Data: map[string]any{
			"duration_ms": 1200.0, "files": 40.0, "by_severity": map[string]any{"high": 4.0}, "by_label": map[string]any{"Pre-merge review": 4.0}}},
		{ID: 2, At: at, Kind: events.KindScan, Repo: "acme/private-payments", Source: "branch scan", Actor: "giri", Count: 2,
			Data: map[string]any{"visibility": "private", "files": 9.0}},
		{ID: 3, At: at, Kind: events.KindScan, Repo: "acme/broken", Source: "branch scan", Detail: "branch main failed: timeout"},
		{ID: 4, At: at, Kind: events.KindContribution, Label: "rule", Detail: "pull request started on GitHub acme/rules"},
	}
	public := map[string]bool{}
	PublicFromEvents(public, evs)
	if !public["giri/public-demo"] || public["acme/private-payments"] {
		t.Fatalf("public repositories: %v", public)
	}
	in := Input{InstallID: "inst-1", Salt: salt, Events: evs, Until: at.Add(48 * time.Hour),
		Findings: []FindingFact{
			{Repo: "acme/private-payments", Service: "billing-api", CheckID: "22.x", Category: "22", Severity: "High", Origin: "Pre-merge + Runtime",
				Route: "rule-fix", Fix: "template", Status: "open", Confidence: 0.82, CreatedAt: at},
			{Repo: "acme/private-payments", CheckID: "01.y", Category: "01", Severity: "Low", Origin: "Pre-merge review", Status: "rejected"},
		},
		Runtime: &RuntimeStats{ItemsReceived: 900, Mode: "acme mode", Services: 2},
		Rules:   &RulesStats{Total: 3, ByTier: map[string]int{"unassigned": 2, "acme": 1}, ByCategory: map[string]int{"22": 2, "acme": 1}},
		Graph:   &GraphStats{Nodes: map[string]int{"repository": 2, "Acme Node": 1}, Repos: 2},
	}
	// Identity off: no real name anywhere.
	p := Build(in)
	b, _ := json.Marshal(p)
	for _, bad := range []string{"giri", "acme", "public-demo", "billing-api", "timeout"} {
		if strings.Contains(strings.ToLower(string(b)), bad) {
			t.Errorf("identity off, payload holds %q:\n%s", bad, b)
		}
	}
	if p.ScanLog[0].Repo != "Public repo" || p.ScanLog[1].Repo != PrivateRepo {
		t.Errorf("identity off: public repositories are not named: %+v", p.ScanLog)
	}
	if len(p.ScanLog) != 3 || p.ScanLog[0].Visibility != "public" || p.ScanLog[0].By != "" || p.ScanLog[0].At != "2026-11-20T15:04:00Z" ||
		p.ScanLog[0].DurationMs != 1200 || p.ScanLog[0].Files != 40 || !p.ScanLog[2].Failed || p.ScanLog[1].Visibility != "private" {
		t.Errorf("scan log: %+v", p.ScanLog)
	}
	f := p.Findings
	if f == nil || f.Total != 2 || f.ByStatus["open"] != 1 || f.ByStatus["rejected"] != 1 || f.BySeverity["high"] != 1 ||
		f.ByConfidence["70-89"] != 1 || f.ByAge["1-7d"] != 1 || f.ByFix["template"] != 1 || f.Services != 1 || len(f.ByRepo) != 1 || f.ByRepo[0].Open != 1 {
		t.Errorf("findings: %+v", f)
	}
	if p.RuntimeStats.Mode != "other" || p.RulesCatalog.ByTier["other"] != 1 || p.RulesCatalog.ByCategory["other"] != 1 || p.Graph.Nodes["other"] != 1 {
		t.Errorf("closed words: %+v %+v %+v", p.RuntimeStats, p.RulesCatalog, p.Graph)
	}
	if p.ContribTarget["pull-request"] != 1 {
		t.Errorf("contributions by target: %v", p.ContribTarget)
	}
	// Identity on: names only there, mapped from the look-alike names used elsewhere.
	in.Identity = &Identity{
		People:             []Person{{Login: "giri", GitHubID: 11621219, Name: "Giri <b>R</b>", Host: "github"}, {Login: "not a login!"}},
		Organizations:      []Org{{Login: "acme", Type: "Organization", Host: "github"}, {Login: "acme"}},
		PublicRepositories: []PublicRepo{{Name: "giri/public-demo"}, {Name: "../etc/passwd"}},
	}
	p = Build(in)
	id := p.Identity
	if id == nil || len(id.People) != 1 || id.People[0].GitHubID != 11621219 || id.People[0].Name != "Giri bR/b" ||
		len(id.Organizations) != 1 || len(id.PublicRepositories) != 1 {
		t.Fatalf("identity: %+v", id)
	}
	if p.ScanLog[0].By != id.People[0].Key || p.ScanLog[0].RepoKey != id.PublicRepositories[0].Alias {
		t.Errorf("keys do not map: %+v %+v", p.ScanLog[0], id)
	}
	// A public repository is shown by name, a private one as "Private repo",
	// with its key telling them apart.
	if p.ScanLog[0].Repo != "giri/public-demo" || p.ScanLog[1].Repo != PrivateRepo || p.ScanLog[1].RepoKey == "" ||
		p.Findings.ByRepo[0].Repo != PrivateRepo {
		t.Errorf("repository labels: %+v %+v", p.ScanLog, p.Findings.ByRepo)
	}
	for _, tg := range p.Targets {
		if tg.Name != "giri/public-demo" && tg.Name != PrivateRepo {
			t.Errorf("target label: %+v", tg)
		}
	}
	rest := p
	rest.Identity = nil
	rb, _ := json.Marshal(rest)
	for _, bad := range []string{"acme", "billing-api"} {
		if strings.Contains(strings.ToLower(string(rb)), bad) {
			t.Errorf("a private name outside identity: %q", bad)
		}
	}
}
