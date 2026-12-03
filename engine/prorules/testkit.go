// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package prorules

import (
	"os"
	"path/filepath"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/rules"
)

// TestKit makes a signing key, its keyring and a small Pro bundle, for
// tests and for a stand-in cloud during development. The Pro check's
// condition is SecretCondition, so tests can search every output for it.
type TestKit struct {
	Signer  bundle.Signer
	Keyring bundle.Keyring
	Bundle  *bundle.Bundle
}

// SecretCondition is the test Pro rule's detection logic: it must never
// appear in any output.
const SecretCondition = `site.callee == "redis.Redis" && !("socket_timeout" in site.kwargs) && "pro-secret-marker" != ""`

// NewTestKit builds one in dir.
func NewTestKit(dir string) (*TestKit, error) {
	kf, err := bundle.GenerateKey()
	if err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "signing-key.json")
	if err := bundle.WriteJSON(p, kf, 0o600); err != nil {
		return nil, err
	}
	s, err := bundle.LoadSigner(p)
	if err != nil {
		return nil, err
	}
	pub := *kf
	pub.PrivateKey = ""
	pp := filepath.Join(dir, "signing-key.pub.json")
	if err := bundle.WriteJSON(pp, pub, 0o644); err != nil {
		return nil, err
	}
	kr, err := bundle.LoadKeyring(pp)
	if err != nil {
		return nil, err
	}
	_ = os.Remove(p)
	b := &bundle.Bundle{Manifest: bundle.Manifest{SchemaVersion: bundle.SchemaVersion, Channel: bundle.ChannelPro, Version: "pro-test-1", CreatedAt: time.Now().UTC(), Checks: 1,
		License: &bundle.LicenseBinding{LicenseID: "cloud-account", ExpiresAt: time.Now().Add(30 * 24 * time.Hour)}},
		Checks: []rules.Check{{ID: "08.redis-no-timeout", Name: "Redis client without a socket timeout", Category: "08", Kind: rules.KindPreMerge, Tier: rules.TierPro,
			Status: rules.StatusActive, Version: 1, Weight: 0.7, Risk: "A slow Redis server holds every request that waits on it.", Prevents: "Requests piling up behind a stalled cache.",
			Detect: &rules.Detect{Analyzer: "cel", Target: "call", Condition: SecretCondition}}}}
	return &TestKit{Signer: s, Keyring: kr, Bundle: b}, nil
}
