// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package signals

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudlink"
	"github.com/tomosuai/tomosu/engine/events"
)

// Whatever the operations log holds, a payload carries no code, paths, real
// names, personal data, secrets or free text.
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
	// The link's counts, from failures whose errors name hosts, addresses
	// and secrets.
	rec := cloudlink.NewRecorder()
	rec.Record(cloudlink.Signals, &url.Error{Op: "Post", URL: "https://acme.example.com/api/v1/signals?k=hunter2",
		Err: &net.DNSError{Err: "no such host", Name: "acme.example.com"}}, 0)
	rec.Record(cloudlink.Signals, errors.New("my own words: sk-live-123 /srv/app"), 0)
	rec.Record(cloudlink.PRI, nil, 503)
	rec.Record(cloudlink.PRI, nil, 200)
	rec.Record("https://acme.example.com", nil, 200)
	p := Build(Input{InstallID: "inst-1", Salt: []byte("0123456789abcdef"), Events: evs, CloudLink: rec.Snapshot(),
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
	onlyCodesInCloudLink(t, b)
	if c := p.CloudLink.Channels[cloudlink.Signals]; c == nil || c.Attempts != 2 || c.Reasons["dns"] != 1 || c.Reasons["other"] != 1 {
		t.Errorf("cloud_link: %s", b)
	}

	// A report that somehow holds free text is cleaned to the closed lists.
	m := cloudlink.Minute(time.Now())
	p = Build(Input{InstallID: "inst-1", CloudLink: &cloudlink.Report{Since: m, Channels: map[string]*cloudlink.ChannelReport{
		"https://acme.example.com": {Attempts: 1, OK: 1},
		"signals": {Attempts: 2, Failed: 2, Reasons: map[string]int{"dial tcp jane@acme: hunter2": 1, "timeout": 1},
			LastFailure: &m, LastReason: "my own words"}}}})
	b, _ = json.Marshal(p)
	for _, bad := range forbidden {
		if strings.Contains(strings.ToLower(string(b)), strings.ToLower(bad)) {
			t.Errorf("payload holds %q:\n%s", bad, b)
		}
	}
	onlyCodesInCloudLink(t, b)

	// No call to the cloud: no section.
	if b, _ := json.Marshal(Build(Input{InstallID: "inst-1"})); strings.Contains(string(b), "cloud_link") {
		t.Errorf("an empty cloud_link is sent: %s", b)
	}
}

// onlyCodesInCloudLink fails unless the payload's cloud_link holds only
// channel and reason codes from the closed lists, counts, and times to the
// minute: any other string (free text, an address, an error) fails it.
func onlyCodesInCloudLink(t *testing.T, payload []byte) {
	t.Helper()
	var p struct {
		CloudLink map[string]json.RawMessage `json:"cloud_link"`
	}
	if err := json.Unmarshal(payload, &p); err != nil || p.CloudLink == nil {
		t.Fatalf("no cloud_link: %v\n%s", err, payload)
	}
	minute := regexp.MustCompile(`^"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:00Z"$`)
	channels := map[string]bool{"signals": true, "pri": true, "pro_rules": true, "llm": true, "ci_gate": true, "sign_in": true, "team": true, "outcomes": true}
	reasons := map[string]bool{"dns": true, "connect": true, "timeout": true, "tls": true, "proxy": true, "auth_rejected": true,
		"rate_limited": true, "bad_request": true, "server_error": true, "other": true}
	isCount := func(raw json.RawMessage) bool {
		var n int
		return json.Unmarshal(raw, &n) == nil && n >= 0
	}
	for k, v := range p.CloudLink {
		switch k {
		case "since":
			if !minute.Match(v) {
				t.Errorf("cloud_link.since %s", v)
			}
		case "channels":
			var chs map[string]map[string]json.RawMessage
			if err := json.Unmarshal(v, &chs); err != nil {
				t.Fatalf("cloud_link.channels: %v", err)
			}
			for name, c := range chs {
				if !channels[name] {
					t.Errorf("cloud_link channel %q", name)
				}
				for f, raw := range c {
					switch f {
					case "attempts", "ok", "failed":
						if !isCount(raw) {
							t.Errorf("cloud_link.%s.%s = %s", name, f, raw)
						}
					case "reasons":
						var rs map[string]json.RawMessage
						_ = json.Unmarshal(raw, &rs)
						for r, n := range rs {
							if !reasons[r] || !isCount(n) {
								t.Errorf("cloud_link.%s.reasons[%q] = %s", name, r, n)
							}
						}
					case "last_ok", "last_failure":
						if !minute.Match(raw) {
							t.Errorf("cloud_link.%s.%s = %s", name, f, raw)
						}
					case "last_reason":
						var r string
						if json.Unmarshal(raw, &r) != nil || !reasons[r] {
							t.Errorf("cloud_link.%s.last_reason = %s", name, raw)
						}
					default:
						t.Errorf("cloud_link.%s has field %q", name, f)
					}
				}
			}
		default:
			t.Errorf("cloud_link has field %q", k)
		}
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
	// The latest snapshot names its signals, so they are sent by id.
	if _, ok := p.Runtime["active"]; ok || p.Runtime["R11.retry-amplification"] != 1 || p.Runtime["R02.p99-latency"] != 4 {
		t.Errorf("runtime signals: %v", p.Runtime)
	}
	// An older engine only counted them.
	p = Build(Input{InstallID: "inst-1", Salt: []byte("0123456789abcdef"), Events: evs[:3]})
	if p.Runtime["active"] != 3 || len(p.Runtime) != 1 {
		t.Errorf("counted runtime signals: %v", p.Runtime)
	}
	// A snapshot with nothing firing clears the ids of an earlier one.
	p = Build(Input{InstallID: "inst-1", Salt: []byte("0123456789abcdef"), Events: []events.Event{evs[4], {ID: 6, At: at.Add(time.Hour), Kind: events.KindSignals}}})
	if len(p.Runtime) != 0 {
		t.Errorf("nothing firing at the end: %v", p.Runtime)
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
		{ID: 1, At: at, Kind: events.KindScan, Repo: "ada-example/public-demo", Source: "public scan", Actor: "ada-example", Count: 4, Data: map[string]any{
			"duration_ms": 1200.0, "files": 40.0, "by_severity": map[string]any{"high": 4.0}, "by_label": map[string]any{"Pre-merge review": 4.0}}},
		{ID: 2, At: at, Kind: events.KindScan, Repo: "acme/private-payments", Source: "branch scan", Actor: "ada-example", Count: 2,
			Data: map[string]any{"visibility": "private", "files": 9.0}},
		{ID: 3, At: at, Kind: events.KindScan, Repo: "acme/broken", Source: "branch scan", Detail: "branch main failed: timeout"},
		{ID: 4, At: at, Kind: events.KindContribution, Label: "rule", Detail: "pull request started on GitHub acme/rules"},
	}
	public := map[string]bool{}
	PublicFromEvents(public, evs)
	if !public["ada-example/public-demo"] || public["acme/private-payments"] {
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
	for _, bad := range []string{"ada-example", "acme", "public-demo", "billing-api", "timeout"} {
		if strings.Contains(strings.ToLower(string(b)), bad) {
			t.Errorf("identity off, payload holds %q:\n%s", bad, b)
		}
	}
	if p.ScanLog[0].Repo != "Public repo" || p.ScanLog[1].Repo != PrivateRepo {
		t.Errorf("identity off: public repositories are not named: %+v", p.ScanLog)
	}
	if len(p.ScanLog) != 3 || p.ScanLog[0].Visibility != "public" || !strings.HasPrefix(p.ScanLog[0].By, "user-") || p.ScanLog[0].At != "2026-11-20T15:04:00Z" ||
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
		People:             []Person{{Login: "ada-example", GitHubID: 1000001, Name: "Ada <b>Example</b>", Host: "github"}, {Login: "not a login!"}},
		Organizations:      []Org{{Login: "acme", Type: "Organization", Host: "github"}, {Login: "acme"}},
		PublicRepositories: []PublicRepo{{Name: "ada-example/public-demo"}, {Name: "../etc/passwd"}},
	}
	p = Build(in)
	id := p.Identity
	if id == nil || len(id.People) != 1 || id.People[0].GitHubID != 1000001 || id.People[0].Name != "Ada bExample/b" ||
		len(id.Organizations) != 1 || len(id.PublicRepositories) != 1 {
		t.Fatalf("identity: %+v", id)
	}
	if p.ScanLog[0].By != id.People[0].Key || p.ScanLog[0].RepoKey != id.PublicRepositories[0].Alias {
		t.Errorf("keys do not map: %+v %+v", p.ScanLog[0], id)
	}
	// A public repository is shown by name, a private one as "Private repo",
	// with its key telling them apart.
	if p.ScanLog[0].Repo != "ada-example/public-demo" || p.ScanLog[1].Repo != PrivateRepo || p.ScanLog[1].RepoKey == "" ||
		p.Findings.ByRepo[0].Repo != PrivateRepo {
		t.Errorf("repository labels: %+v %+v", p.ScanLog, p.Findings.ByRepo)
	}
	for _, tg := range p.Targets {
		if tg.Name != "ada-example/public-demo" && tg.Name != PrivateRepo {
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

// Gaps found from the admin page's wireframes: who ran
// each scan, a team-wide repository key, what each person did, signal ids,
// repository owners, the PRI handle, per-rule outcomes and names, findings
// by category and rule per repository, failed scans and runtime changes.
func TestGapsForTheAdminPage(t *testing.T) {
	salt := []byte("0123456789abcdef")
	team := []byte("team-secret-0123456789")
	at := time.Date(2026, 11, 21, 9, 30, 0, 0, time.UTC)
	evs := []events.Event{
		{ID: 1, At: at, Kind: events.KindScan, Repo: "https://github.com/acme/payments.git", Source: "cli", Actor: "ada-example", Count: 1,
			Data: map[string]any{"actor_host": "github", "duration_ms": 900.0}},
		{ID: 2, At: at, Kind: events.KindScan, Repo: "acme/payments", Source: "cli", Actor: "dev.one", Data: map[string]any{"failed": true, "actor_host": "gitlab"}},
		{ID: 3, At: at, Kind: events.KindReaction, Repo: "acme/payments", CheckID: "22.retry", Category: "22", Label: "accepted", Actor: "ada-example",
			Data: map[string]any{"impact": "-50% or more"}},
		{ID: 4, At: at.Add(24 * time.Hour), Kind: events.KindReaction, CheckID: "22.retry", Label: "rejected", Detail: "false-positive", Actor: "ada-example"},
		{ID: 5, At: at, Kind: events.KindScan, Repo: "acme/payments", Source: "cli", Actor: "ui"},
	}
	known := func(id string) bool { return id == "22.retry" }
	in := Input{InstallID: "inst-1", Salt: salt, TeamSalt: team, Events: evs, Known: known, Until: at.Add(48 * time.Hour),
		RuleInfo:    func(id string) (string, int, bool) { return "Retry without idempotency", 3, id == "22.retry" },
		KeptByCheck: map[string]int{"22.retry": 2}, RevertedByCheck: map[string]int{"22.retry": 1},
		Usage:    map[string]int{"who:github:ada-example:page.findings": 3, "who:github:ada-example:cmd.scan": 2, "page.findings": 3},
		Findings: []FindingFact{{Repo: "acme/payments", CheckID: "22.retry", Category: "22", Severity: "High", Origin: "Runtime", Status: "open"}},
	}
	p := Build(in)
	// 1 and 3: who ran each scan, and what each person did.
	ada := PersonKey(salt, "github", "ada-example")
	dev := PersonKey(salt, "gitlab", "dev.one")
	if p.ScanLog[0].By != ada || p.ScanLog[1].By != dev || p.ScanLog[2].By != "" {
		t.Errorf("scan by: %+v", p.ScanLog)
	}
	var g *PersonActivity
	for i := range p.PeopleActivity {
		if p.PeopleActivity[i].Key == ada {
			g = &p.PeopleActivity[i]
		}
	}
	if g == nil || g.Scans != 1 || g.Accepted != 1 || g.Rejected != 1 || g.Reasons["false-positive"] != 1 || g.Pages["page.findings"] != 3 ||
		g.Commands["scan"] != 2 || len(g.ActiveDays) != 2 || len(p.PeopleActivity) != 2 {
		t.Errorf("people activity: %+v", p.PeopleActivity)
	}
	// 2: the same repository, written two ways, has one team key.
	if p.ScanLog[0].TeamKey == "" || p.ScanLog[0].TeamKey != p.ScanLog[1].TeamKey || p.ScanLog[0].RepoKey == p.ScanLog[1].RepoKey {
		t.Errorf("team keys: %+v", p.ScanLog)
	}
	// 6: the PRI handle.
	for _, tg := range p.Targets {
		if tg.Kind == "repository" && (len(tg.PRIHandle) != 32 || tg.TeamKey == "") {
			t.Errorf("target: %+v", tg)
		}
	}
	// 7 and 12: per-rule outcomes, impact, name and version.
	if len(p.Rules) != 1 || p.Rules[0].Kept != 2 || p.Rules[0].Reverted != 1 || p.Rules[0].Impact["-50% or more"] != 1 ||
		p.Rules[0].CheckVersion != 3 || p.Rules[0].Name != "Retry without idempotency" {
		t.Errorf("rules: %+v", p.Rules)
	}
	// 8: findings by category and rule per repository.
	if r := p.Findings.ByRepo[0]; r.ByCategory["22"] != 1 || r.ByCheck["22.retry"] != 1 || r.TeamKey == "" {
		t.Errorf("findings by repo: %+v", r)
	}
	// 10: failed scans.
	if !p.ScanLog[1].Failed || p.Scans.Failed != 1 {
		t.Errorf("failed scans: %+v %+v", p.ScanLog[1], p.Scans)
	}
	// 5: owners only in identity, and only while identity is on.
	if p.Identity != nil {
		t.Errorf("identity off: %+v", p.Identity)
	}
	in.Identity = &Identity{}
	p = Build(in)
	if p.Identity == nil || len(p.Identity.RepoOwners) != 2 || p.Identity.RepoOwners[0].Owner != "acme" {
		t.Errorf("repository owners: %+v", p.Identity)
	}
	// The per-person counters stay local: never sent by login.
	b, _ := json.Marshal(p.PeopleActivity)
	if strings.Contains(string(b), "ada-example") || strings.Contains(string(b), "who:") {
		t.Errorf("people activity names a person: %s", b)
	}
	// Without the team secret there are no team keys.
	in.TeamSalt = nil
	if p = Build(in); p.ScanLog[0].TeamKey != "" {
		t.Errorf("team key without a team secret")
	}
}

func TestRepoSlugAndRuntimeChanges(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/payments.git": "acme/payments",
		"git@github.com:acme/payments.git":     "acme/payments",
		"acme/payments":                        "acme/payments",
		"https://gitlab.com/grp/sub/proj":      "grp/sub/proj",
		"payments":                             "",
		"/home/me/payments":                    "",
	} {
		if got := RepoSlug(in); got != want {
			t.Errorf("RepoSlug(%q) = %q, want %q", in, got, want)
		}
	}
	b := RuntimeBaseline{Received: 100, Accepted: 90, Dropped: 10, Spans: 50}
	d := b.Since(RuntimeStats{ItemsReceived: 150, ItemsAccepted: 130, ItemsDropped: 20, Spans: 80})
	if d.ItemsReceived != 50 || d.ItemsAccepted != 40 || d.ItemsDropped != 10 || d.Spans != 30 || d.Counters != CountersSinceLastUpload {
		t.Errorf("change: %+v", d)
	}
	// Restarted: the totals are the change.
	d = b.Since(RuntimeStats{ItemsReceived: 20, ItemsAccepted: 20})
	if d.ItemsReceived != 20 || d.ItemsAccepted != 20 {
		t.Errorf("after a restart: %+v", d)
	}
	if WhoCounter("github", "ada-example", "page.findings") != "who:github:ada-example:page.findings" || WhoCounter("github", "not a login", "page.x") != "" {
		t.Errorf("who counter")
	}
}
