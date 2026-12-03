// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package testbundle builds small signed bundles for tests.
package testbundle

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Key is a throwaway signing key written to a temp dir.
type Key struct {
	Signer            *bundle.Ed25519Signer
	Keyring           bundle.Keyring
	PrivPath, PubPath string
}

// NewKey creates a key pair under dir.
func NewKey(t testing.TB, dir string) *Key {
	t.Helper()
	k, err := bundle.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	priv, pub := filepath.Join(dir, k.KeyID+".json"), filepath.Join(dir, k.KeyID+".pub.json")
	if err := bundle.WriteJSON(priv, k, 0o600); err != nil {
		t.Fatal(err)
	}
	pk := *k
	pk.PrivateKey = ""
	if err := bundle.WriteJSON(pub, pk, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := bundle.LoadSigner(priv)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := bundle.LoadKeyring(pub)
	if err != nil {
		t.Fatal(err)
	}
	return &Key{Signer: s, Keyring: kr, PrivPath: priv, PubPath: pub}
}

// Options for Make.
type Options struct {
	Channel   bundle.Channel
	Version   string
	CreatedAt time.Time
	License   *bundle.LicenseBinding
}

// Set is a fixture rules set with one check per tier.
func Set() *rules.Set {
	s := rules.NewSet()
	s.Categories["01"] = rules.Category{ID: "01", Name: "Stability"}
	for _, c := range []struct {
		id string
		t  rules.Tier
	}{{"01.community", rules.TierCommunity}, {"01.pro", rules.TierPro}, {"01.unassigned", rules.TierUnassigned}} {
		s.Checks[c.id] = &rules.Check{ID: c.id, Category: "01", Kind: rules.KindPreMerge, Name: c.id, Version: 1, Tier: c.t, Status: rules.StatusCandidate}
	}
	return s
}

// Make returns encoded bundle bytes and signature bytes.
func Make(t testing.TB, k *Key, o Options) (data, sig []byte) {
	t.Helper()
	if o.Channel == "" {
		o.Channel = bundle.ChannelCommunity
	}
	b, err := bundle.Build(Set(), bundle.BuildOptions{Channel: o.Channel, Version: o.Version, CreatedAt: o.CreatedAt, License: o.License})
	if err != nil {
		t.Fatal(err)
	}
	data, err = b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	s, err := bundle.Sign(k.Signer, data)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ = json.Marshal(s)
	return data, sig
}
