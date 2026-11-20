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
