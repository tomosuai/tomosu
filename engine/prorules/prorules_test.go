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

func TestEnvelopeOpensOnlyOnItsInstall(t *testing.T) {
	kit, err := NewTestKit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := NewKey()
	other, _ := NewKey()
	now := time.Now()
	e, err := Seal(kit.Signer, kit.Bundle, mine.Public(), "v1", "acct-1", "wm-acct-1", now, now.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(e)
	if strings.Contains(string(raw), "pro-secret-marker") || strings.Contains(string(raw), "socket_timeout") || strings.Contains(string(raw), "wm-acct-1") {
		t.Fatal("the envelope shows the detection logic or the watermark")
	}
	if !strings.Contains(string(raw), "Redis client without a socket timeout") {
		t.Error("the manifest names the rule")
	}
	b, err := Open(kit.Keyring, e, mine, now, false)
	if err != nil || len(b.Checks) != 1 || b.Checks[0].Detect.Condition != SecretCondition {
		t.Fatalf("open: %v", err)
	}
	if _, err := Open(kit.Keyring, e, other, now, false); !errors.Is(err, ErrOtherKey) {
		t.Errorf("another install: %v", err)
	}
	if _, err := Open(kit.Keyring, e, mine, now.Add(25*time.Hour), false); !errors.Is(err, ErrExpired) {
		t.Errorf("after expiry: %v", err)
	}
	// Tampering with the manifest or the ciphertext is caught by the signature.
	bad := *e
	bad.Manifest.ExpiresAt = now.Add(100 * 24 * time.Hour)
	if _, err := Open(kit.Keyring, &bad, mine, now, false); err == nil {
		t.Error("a changed expiry opened")
	}
	bad = *e
	flip := "A"
	if e.Ciphertext[0] == 'A' {
		flip = "B"
	}
	bad.Ciphertext = flip + e.Ciphertext[1:]
	if _, err := Open(kit.Keyring, &bad, mine, now, false); err == nil {
		t.Error("changed ciphertext opened")
	}
	// The readable format is refused unless allowed.
	r, _ := SealReadable(kit.Signer, kit.Bundle, "v1", "acct-1", now, now.Add(time.Hour))
	if _, err := Open(kit.Keyring, r, mine, now, false); !errors.Is(err, ErrReadable) {
		t.Errorf("readable by default: %v", err)
	}
	if b, err := Open(kit.Keyring, r, nil, now, true); err != nil || len(b.Checks) != 1 {
		t.Errorf("readable when allowed: %v", err)
	}
}

func TestManagerKeepsCiphertextOnlyAndWorksOffline(t *testing.T) {
	dir := t.TempDir()
	kit, err := NewTestKit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var applied []*rules.Check
	entitled := true
	calls := 0
	m := New(Config{Dir: dir, Keyring: kit.Keyring, Entitled: func() bool { return entitled },
		Apply: func(cs []*rules.Check, v string) { applied = cs },
		Fetch: func(ctx context.Context, req Request) (Response, error) {
			calls++
			if req.Have == "v1" {
				return Response{Status: AnswerCurrent}, nil
			}
			e, err := Seal(kit.Signer, kit.Bundle, req.InstallKey, "v1", "acct-1", "wm", time.Now(), time.Now().Add(24*time.Hour))
			return Response{Status: AnswerOK, Envelope: e}, err
		}})
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := m.Status()
	if !st.Active || st.Checks != 1 || len(applied) != 1 || st.Rules[0].Name == "" || st.Version != "v1" {
		t.Fatalf("status %+v", st)
	}
	stb, _ := json.Marshal(st)
	if strings.Contains(string(stb), "pro-secret-marker") {
		t.Fatal("the status shows detection logic")
	}
	// Nothing in the data folder holds the rule in the clear.
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, _ error) error {
		if fi != nil && !fi.IsDir() {
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), "pro-secret-marker") {
				t.Errorf("%s holds the Pro rule in the clear", p)
			}
		}
		return nil
	})
	if fi, err := os.Stat(filepath.Join(dir, "install-key.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("install key: %v %v", fi, err)
	}
	// Up to date: nothing downloaded again.
	_ = m.Refresh(context.Background())
	if calls != 2 || !m.Status().Active {
		t.Errorf("calls %d", calls)
	}
	// After a restart, offline and signed out, the kept envelope still works.
	entitled = false
	applied = nil
	m2 := New(Config{Dir: dir, Keyring: kit.Keyring, Entitled: func() bool { return false }, Apply: func(cs []*rules.Check, v string) { applied = cs }})
	if err := m2.Load(); err != nil || len(applied) != 1 {
		t.Fatalf("offline load: %v %d", err, len(applied))
	}
	// Past the expiry it stops, without error to anyone else.
	m3 := New(Config{Dir: dir, Keyring: kit.Keyring, Now: func() time.Time { return time.Now().Add(48 * time.Hour) }, Apply: func(cs []*rules.Check, v string) { applied = cs }})
	if err := m3.Load(); !errors.Is(err, ErrExpired) || applied != nil || m3.Status().Active {
		t.Errorf("expired: %v %d", err, len(applied))
	}
	// A copy of the folder's envelope on another install does not open.
	other := t.TempDir()
	b, _ := os.ReadFile(filepath.Join(dir, "envelope.json"))
	_ = os.WriteFile(filepath.Join(other, "envelope.json"), b, 0o600)
	m4 := New(Config{Dir: other, Keyring: kit.Keyring, Apply: func(cs []*rules.Check, v string) { applied = cs }})
	if err := m4.Load(); !errors.Is(err, ErrOtherKey) {
		t.Errorf("copied to another install: %v", err)
	}
}

func TestNotEntitledFetchesNothing(t *testing.T) {
	m := New(Config{Dir: t.TempDir(), Entitled: func() bool { return false }, Fetch: func(context.Context, Request) (Response, error) {
		t.Fatal("asked the cloud without a Pro sign-in")
		return Response{}, nil
	}})
	if err := m.Refresh(context.Background()); err != nil || m.Status().Active {
		t.Error(err)
	}
}
