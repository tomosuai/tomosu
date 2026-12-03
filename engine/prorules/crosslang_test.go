// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package prorules

// The Tomosu cloud backend (a Node service) seals Pro rules in Node. The engine opens
// them in Go, after re-marshalling the envelope with encoding/json and checking the signature, so the two must
// agree byte for byte. This test opens an envelope SEALED BY NODE (testdata/node-golden/envelope.json), whose encrypted
// content is the rule YAML in testdata/node-golden/rules, and checks that it opens and loads, and that every kind of
// tampering is refused.
//
// The keys in testdata/node-golden are throwaway test keys; they protect nothing.
//
// Regenerate after changing the Node sealer or the rule YAML:
//
//	(in the Tomosu cloud backend) npm run golden:pro-rules   (writes envelope.json)
//	cd engine && go test ./prorules
//
// The keys are rewritten only with UPDATE_NODE_GOLDEN=1 go test ./prorules -run TestWriteNodeGoldenInputs.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
)

const goldenDir = "testdata/node-golden"

func TestWriteNodeGoldenInputs(t *testing.T) {
	if os.Getenv("UPDATE_NODE_GOLDEN") == "" {
		t.Skip("set UPDATE_NODE_GOLDEN=1 to rewrite the inputs of the Node golden envelope")
	}
	if err := os.MkdirAll(goldenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The install key and the signing key of the golden envelope.
	if _, err := LoadOrCreateKey(goldenDir); err != nil {
		t.Fatal(err)
	}
	sk, err := bundle.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := bundle.WriteJSON(filepath.Join(goldenDir, "signing.json"), sk, 0o644); err != nil {
		t.Fatal(err)
	}
	pub := *sk
	pub.PrivateKey = ""
	if err := bundle.WriteJSON(filepath.Join(goldenDir, "signing.pub.json"), pub, 0o644); err != nil {
		t.Fatal(err)
	}
}

func loadGolden(t *testing.T) (*Envelope, *InstallKey, bundle.Keyring) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(goldenDir, "envelope.json"))
	if err != nil {
		t.Skipf("no Node golden envelope yet: %v", err)
	}
	var e Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatal(err)
	}
	key, err := LoadOrCreateKey(goldenDir)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := bundle.LoadKeyring(filepath.Join(goldenDir, "signing.pub.json"))
	if err != nil {
		t.Fatal(err)
	}
	return &e, key, kr
}

func TestNodeSealedEnvelopeOpens(t *testing.T) {
	e, key, kr := loadGolden(t)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	b, prompts, err := OpenWithPrompts(kr, e, key, now, false)
	if err != nil {
		t.Fatalf("the engine cannot open an envelope sealed by Node: %v", err)
	}
	// The Pro prompts travel in the same envelope (prompts/<name>.txt) and arrive byte for byte.
	if len(prompts) != 2 || prompts["validate"] != "{{default}}\n\nGolden Pro guidance for validation <checks> & more.\n" ||
		prompts["review"] != "Golden review prompt without the open one.\n" {
		t.Fatalf("prompts: %q", prompts)
	}
	pro := ProChecks(b)
	if len(pro) != 1 || pro[0].Detect == nil || pro[0].Detect.Condition != SecretCondition || pro[0].ID != "08.redis-no-timeout" {
		t.Fatalf("the rules that were sealed did not load: %+v", pro)
	}
	if pro[0].Prevents != "Requests <piling> up & waiting behind a stalled cache." {
		t.Errorf("rule text changed on the way: %q", pro[0].Prevents)
	}
	if len(e.Manifest.Rules) != 1 || e.Manifest.Rules[0].ID != "08.redis-no-timeout" || e.Manifest.Checks != 1 {
		t.Errorf("manifest does not describe the sealed rules: %+v", e.Manifest)
	}
	if e.Manifest.Account == "" || e.Manifest.InstallKey != key.Public() {
		t.Errorf("manifest: account %q install key %q", e.Manifest.Account, e.Manifest.InstallKey)
	}

	// The wire form never shows the detection logic.
	raw, _ := os.ReadFile(filepath.Join(goldenDir, "envelope.json"))
	for _, s := range []string{"pro-secret-marker", "socket_timeout", "watermark", "Golden Pro guidance", "Golden review prompt"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("the envelope shows %q", s)
		}
	}

	// Another install cannot open it.
	other, _ := NewKey()
	if _, err := Open(kr, e, other, now, false); !errors.Is(err, ErrOtherKey) {
		t.Errorf("another install: %v", err)
	}
	// After its expiry it stops.
	if _, err := Open(kr, e, key, e.Manifest.ExpiresAt.Add(time.Second), false); !errors.Is(err, ErrExpired) {
		t.Errorf("after expiry: %v", err)
	}
	// Any change is caught before anything is decrypted.
	flip := func(s string) string {
		if s[0] == 'A' {
			return "B" + s[1:]
		}
		return "A" + s[1:]
	}
	bad := *e
	bad.Ciphertext = flip(e.Ciphertext)
	if _, err := Open(kr, &bad, key, now, false); err == nil {
		t.Error("changed ciphertext opened")
	}
	bad = *e
	bad.Manifest.Rules = append([]RuleInfo(nil), e.Manifest.Rules...)
	bad.Manifest.Rules[0].Name += "x"
	if _, err := Open(kr, &bad, key, now, false); err == nil {
		t.Error("changed manifest opened")
	}
	bad = *e
	w := *e.Wrapped
	w.Ciphertext = flip(w.Ciphertext)
	bad.Wrapped = &w
	if _, err := Open(kr, &bad, key, now, false); err == nil {
		t.Error("changed wrapped key opened")
	}
	// A signature from an untrusted key is refused.
	if _, err := Open(bundle.Keyring{}, e, key, now, false); err == nil {
		t.Error("opened with an empty keyring")
	}
}
