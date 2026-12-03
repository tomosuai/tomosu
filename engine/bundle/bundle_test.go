// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package bundle

import (
	"errors"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/rules"
)

// fixture builds a small set with explicit tiers. The real catalogue is all
// tier unassigned during development, so channel behaviour is tested here.
func fixture() *rules.Set {
	s := rules.NewSet()
	s.Categories["01"] = rules.Category{ID: "01", Name: "Stability"}
	s.Categories["R11"] = rules.Category{ID: "R11", Name: "Dependencies"}
	add := func(id, cat string, k rules.Kind, t rules.Tier, st rules.Status, pairs ...string) {
		s.Checks[id] = &rules.Check{ID: id, Category: cat, Kind: k, Name: id, Version: 1, Tier: t, Status: st, PairsWith: pairs}
	}
	add("01.free", "01", rules.KindPreMerge, rules.TierCommunity, rules.StatusActive, "R11.free", "R11.pro")
	add("01.pro", "01", rules.KindPreMerge, rules.TierPro, rules.StatusActive, "R11.pro")
	add("01.new", "01", rules.KindPreMerge, rules.TierUnassigned, rules.StatusCandidate)
	add("01.old", "01", rules.KindPreMerge, rules.TierCommunity, rules.StatusRetired)
	add("R11.free", "R11", rules.KindRuntime, rules.TierCommunity, rules.StatusActive)
	add("R11.pro", "R11", rules.KindRuntime, rules.TierPro, rules.StatusActive)
	return s
}

var now = time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)

func ids(b *Bundle) map[string]bool {
	m := map[string]bool{}
	for _, c := range b.Checks {
		m[c.ID] = true
	}
	return m
}

func TestChannelsCarryTheRightChecks(t *testing.T) {
	com, _ := Build(fixture(), BuildOptions{Channel: ChannelCommunity, Version: "2026.11.0", CreatedAt: now})
	pro, _ := Build(fixture(), BuildOptions{Channel: ChannelPro, Version: "2026.11.0", CreatedAt: now,
		License: &LicenseBinding{LicenseID: "lic-1", ExpiresAt: now.AddDate(1, 0, 0)}})
	dev, _ := Build(fixture(), BuildOptions{Channel: ChannelDev, Version: "dev", CreatedAt: now})

	if got := ids(com); len(got) != 2 || !got["01.free"] || !got["R11.free"] {
		t.Errorf("community = %v", got)
	}
	if got := ids(pro); len(got) != 4 || got["01.new"] {
		t.Errorf("pro = %v", got)
	}
	if got := ids(dev); !got["01.new"] || got["01.old"] {
		t.Errorf("dev must include unassigned and exclude retired: %v", got)
	}
	// A community bundle must not reveal pro checks through pairings.
	for _, c := range com.Checks {
		for _, p := range c.PairsWith {
			if p == "R11.pro" {
				t.Errorf("%s leaks pairing to pro check", c.ID)
			}
		}
	}
	if _, err := Build(fixture(), BuildOptions{Channel: ChannelPro, Version: "x"}); err == nil {
		t.Error("pro bundle without license must be refused")
	}
}

func signed(t *testing.T, b *Bundle) (*Candidate, Keyring, *Ed25519Signer) {
	t.Helper()
	k, _ := GenerateKey()
	s, kr := signerFrom(t, k)
	data, _ := b.Encode()
	sig, err := Sign(s, data)
	if err != nil {
		t.Fatal(err)
	}
	return &Candidate{Data: data, Sig: sig}, kr, s
}

func TestSignVerifyAndTamper(t *testing.T) {
	b, _ := Build(fixture(), BuildOptions{Channel: ChannelCommunity, Version: "v1", CreatedAt: now})
	c, kr, _ := signed(t, b)
	if _, err := VerifyAndDecode(kr, c.Data, c.Sig, "", now); err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), c.Data...)
	tampered[len(tampered)/2] ^= 1
	if err := Verify(kr, tampered, c.Sig); !errors.Is(err, ErrDigestMismatch) {
		t.Errorf("tampered: %v", err)
	}
	if err := Verify(kr, c.Data, nil); !errors.Is(err, ErrUnsigned) {
		t.Errorf("unsigned: %v", err)
	}
	other, _ := GenerateKey()
	_, otherKR := signerFrom(t, other)
	if err := Verify(otherKR, c.Data, c.Sig); !errors.Is(err, ErrUntrustedKey) {
		t.Errorf("untrusted: %v", err)
	}
}

func TestKeyRotationTrustsBothKeys(t *testing.T) {
	b, _ := Build(fixture(), BuildOptions{Channel: ChannelCommunity, Version: "v1", CreatedAt: now})
	c1, kr1, _ := signed(t, b)
	c2, kr2, _ := signed(t, b)
	both := Keyring{}
	for k, v := range kr1 {
		both[k] = v
	}
	for k, v := range kr2 {
		both[k] = v
	}
	for _, c := range []*Candidate{c1, c2} {
		if err := Verify(both, c.Data, c.Sig); err != nil {
			t.Error(err)
		}
	}
}

func TestLapsedLicenseFallsBackToCommunity(t *testing.T) {
	k, _ := GenerateKey()
	s, kr := signerFrom(t, k)
	mk := func(b *Bundle) *Candidate {
		d, _ := b.Encode()
		sig, _ := Sign(s, d)
		return &Candidate{Data: d, Sig: sig}
	}
	com, _ := Build(fixture(), BuildOptions{Channel: ChannelCommunity, Version: "c1", CreatedAt: now})
	pro, _ := Build(fixture(), BuildOptions{Channel: ChannelPro, Version: "p1", CreatedAt: now,
		License: &LicenseBinding{LicenseID: "lic-1", ExpiresAt: now.Add(24 * time.Hour)}})

	got, err := SelectBest(kr, mk(pro), mk(com), "lic-1", now)
	if err != nil || got.Manifest.Channel != ChannelPro {
		t.Fatalf("valid license should get pro: %v %v", got.Manifest.Channel, err)
	}
	got, err = SelectBest(kr, mk(pro), mk(com), "lic-1", now.Add(48*time.Hour))
	if got == nil || got.Manifest.Channel != ChannelCommunity || !errors.Is(err, ErrLicense) {
		t.Fatalf("expired license should fall back to community with a reason: %v %v", got, err)
	}
	got, _ = SelectBest(kr, mk(pro), mk(com), "someone-else", now)
	if got.Manifest.Channel != ChannelCommunity {
		t.Fatal("other license must not unlock pro")
	}
}

func TestStoreKillSwitchAndRollbackWithoutRestart(t *testing.T) {
	st := NewStore()
	v1, _ := Build(fixture(), BuildOptions{Channel: ChannelDev, Version: "v1", CreatedAt: now})
	v2, _ := Build(fixture(), BuildOptions{Channel: ChannelDev, Version: "v2", CreatedAt: now, Disabled: []string{"01.pro"}})
	st.Install(v1)
	if !st.Current().Enabled("01.pro") {
		t.Fatal("01.pro should be enabled in v1")
	}
	st.Install(v2)
	if st.Current().Enabled("01.pro") {
		t.Fatal("manifest kill switch must disable 01.pro")
	}
	if err := st.Rollback(); err != nil || st.Current().Version() != "v1" || !st.Current().Enabled("01.pro") {
		t.Fatalf("rollback failed: %v", err)
	}
	st.Disable("01.free")
	if st.Current().Enabled("01.free") {
		t.Fatal("local disable must take effect immediately")
	}
	st.Enable("01.free")
	if !st.Current().Enabled("01.free") {
		t.Fatal("local enable must take effect immediately")
	}
}

func signerFrom(t *testing.T, k *KeyFile) (*Ed25519Signer, Keyring) {
	t.Helper()
	dir := t.TempDir()
	priv, pub := dir+"/k.json", dir+"/k.pub.json"
	if err := WriteJSON(priv, k, 0o600); err != nil {
		t.Fatal(err)
	}
	pk := *k
	pk.PrivateKey = ""
	if err := WriteJSON(pub, pk, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSigner(priv)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := LoadKeyring(pub)
	if err != nil {
		t.Fatal(err)
	}
	return s, kr
}

// The whole v1 catalogue round-trips through a signed dev bundle.
func TestCatalogueRoundTrip(t *testing.T) {
	set, err := rules.LoadPaths("../../rules/v1")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Build(set, BuildOptions{Channel: ChannelDev, Version: "dev", CreatedAt: now})
	c, kr, _ := signed(t, b)
	got, err := VerifyAndDecode(kr, c.Data, c.Sig, "", now)
	if err != nil {
		t.Fatal(err)
	}
	// Retired entries (covered by another rule, or left to Tomosu Agent) are never shipped.
	shipped := 0
	for _, c := range set.Checks {
		if c.Status != rules.StatusRetired {
			shipped++
		}
	}
	if len(got.Checks) != shipped {
		t.Fatalf("round trip lost checks: %d vs %d", len(got.Checks), shipped)
	}
	com, _ := Build(set, BuildOptions{Channel: ChannelCommunity, Version: "c", CreatedAt: now})
	if len(com.Checks) == 0 {
		t.Fatalf("the community rules must ship in the community channel")
	}
	for _, c := range com.Checks {
		if c.Tier != rules.TierCommunity {
			t.Fatalf("only community checks may ship in the community channel; %s is %s", c.ID, c.Tier)
		}
	}
}
