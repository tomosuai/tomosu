// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package prorules

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/rules"
)

// A Pro rule as the cloud sends it (YAML), and Pro prompts next to it.
const proRuleYAML = `checks:
  - id: 08.redis-no-timeout
    name: Redis client without a socket timeout
    category: "08"
    kind: pre-merge
    tier: pro
    status: active
    version: 1
    weight: 0.7
    risk: A slow Redis server holds every request that waits on it.
    prevents: Requests piling up behind a stalled cache.
    detect:
      analyzer: cel
      target: call
      condition: 'site.callee == "redis.Redis" && !("socket_timeout" in site.kwargs) && "pro-secret-marker" != ""'
`

const proPromptSecret = "PRO-PROMPT-SECRET-TEXT"

func filesWithPrompts() map[string]string {
	return map[string]string{
		"redis/check.yaml":       proRuleYAML,
		"prompts/validate.txt":   "{{default}}\n" + proPromptSecret + " validate",
		"prompts/review.txt":     "{{default}}\n" + proPromptSecret + " review",
		"redis/tests/example.py": "ignored",
	}
}

var proRuleInfo = []RuleInfo{{ID: "08.redis-no-timeout", Name: "Redis client without a socket timeout", Category: "08", Kind: "pre-merge"}}

func TestPromptsOpenWithTheRulesAndOnlyThere(t *testing.T) {
	kit, err := NewTestKit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := NewKey()
	now := time.Now()
	e, err := SealFiles(kit.Signer, filesWithPrompts(), proRuleInfo, mine.Public(), "v1", "acct", "wm", now, now.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(e)
	if strings.Contains(string(raw), proPromptSecret) {
		t.Fatal("prompt text readable in the envelope")
	}
	b, prompts, err := OpenWithPrompts(kit.Keyring, e, mine, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Checks) != 1 || b.Checks[0].ID != "08.redis-no-timeout" {
		t.Fatalf("rules: %+v", b.Checks)
	}
	if len(prompts) != 2 || !strings.Contains(prompts["validate"], proPromptSecret) || !strings.HasPrefix(prompts["review"], "{{default}}") {
		t.Fatalf("prompts: %v", prompts)
	}
	// Open (the older API) still returns the rules of the same package.
	if b2, err := Open(kit.Keyring, e, mine, now, false); err != nil || len(b2.Checks) != 1 {
		t.Fatalf("Open: %v", err)
	}
	// A package with rules only (what older clouds send) has no prompts.
	only := map[string]string{"redis/check.yaml": proRuleYAML}
	e2, _ := SealFiles(kit.Signer, only, proRuleInfo, mine.Public(), "v1", "acct", "wm", now, now.Add(time.Hour))
	if _, p, err := OpenWithPrompts(kit.Keyring, e2, mine, now, false); err != nil || p != nil {
		t.Fatalf("rules only: %v %v", p, err)
	}
	// An oversized or nested prompt is refused like damaged content.
	bad := filesWithPrompts()
	bad["prompts/review.txt"] = strings.Repeat("x", maxPromptBytes+1)
	e3, _ := SealFiles(kit.Signer, bad, proRuleInfo, mine.Public(), "v1", "acct", "wm", now, now.Add(time.Hour))
	if _, _, err := OpenWithPrompts(kit.Keyring, e3, mine, now, false); !errors.Is(err, ErrTampered) {
		t.Errorf("oversized prompt: %v", err)
	}
	bad = filesWithPrompts()
	bad["prompts/x/review.txt"] = "x"
	e4, _ := SealFiles(kit.Signer, bad, proRuleInfo, mine.Public(), "v1", "acct", "wm", now, now.Add(time.Hour))
	if _, _, err := OpenWithPrompts(kit.Keyring, e4, mine, now, false); !errors.Is(err, ErrTampered) {
		t.Errorf("nested prompt: %v", err)
	}
}

func TestManagerAppliesPromptsAndTakesThemOutAtExpiry(t *testing.T) {
	dir := t.TempDir()
	kit, err := NewTestKit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var prompts map[string]string
	var applied []*rules.Check
	m := New(Config{Dir: dir, Keyring: kit.Keyring, Entitled: func() bool { return true }, Source: func() string { return "license key" },
		Apply:        func(cs []*rules.Check, v string) { applied = cs },
		ApplyPrompts: func(p map[string]string) { prompts = p },
		Fetch: func(ctx context.Context, req Request) (Response, error) {
			e, err := SealFiles(kit.Signer, filesWithPrompts(), proRuleInfo, req.InstallKey, "v1", "acct", "wm", time.Now(), time.Now().Add(24*time.Hour))
			return Response{Status: AnswerOK, Envelope: e}, err
		}})
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := m.Status()
	if len(applied) != 1 || len(prompts) != 2 || st.Prompts != 2 || st.Source != "license key" {
		t.Fatalf("applied %d prompts %d status %+v", len(applied), len(prompts), st)
	}
	stb, _ := json.Marshal(st)
	if strings.Contains(string(stb), proPromptSecret) {
		t.Fatal("status shows prompt text")
	}
	// Neither rules nor prompts are written readable to the data folder.
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, _ error) error {
		if fi != nil && !fi.IsDir() {
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), proPromptSecret) || strings.Contains(string(b), "pro-secret-marker") {
				t.Errorf("%s holds Pro content in the clear", p)
			}
		}
		return nil
	})
	// Restarted past the expiry: rules and prompts both go.
	prompts, applied = map[string]string{"stale": "x"}, nil
	m2 := New(Config{Dir: dir, Keyring: kit.Keyring, Now: func() time.Time { return time.Now().Add(48 * time.Hour) },
		Apply: func(cs []*rules.Check, v string) { applied = cs }, ApplyPrompts: func(p map[string]string) { prompts = p }})
	if err := m2.Load(); !errors.Is(err, ErrExpired) || prompts != nil || applied != nil {
		t.Errorf("expired: %v prompts %v", err, prompts)
	}
}

func TestInstallLimitKeepsTheRulesInUse(t *testing.T) {
	dir := t.TempDir()
	kit, err := NewTestKit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	limit := false
	m := New(Config{Dir: dir, Keyring: kit.Keyring, Entitled: func() bool { return true }, Apply: func([]*rules.Check, string) {},
		Fetch: func(ctx context.Context, req Request) (Response, error) {
			if limit {
				return Response{Status: AnswerInstallLimit, MaxInstalls: 10}, nil
			}
			e, err := SealFiles(kit.Signer, filesWithPrompts(), proRuleInfo, req.InstallKey, "v1", "acct", "wm", time.Now(), time.Now().Add(24*time.Hour))
			return Response{Status: AnswerOK, Envelope: e}, err
		}})
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	limit = true
	err = m.Refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "maximum of 10 engines") {
		t.Fatalf("install limit: %v", err)
	}
	if st := m.Status(); !st.Active || !strings.Contains(st.LastError, "maximum") {
		t.Errorf("status %+v", st)
	}
}
