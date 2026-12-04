// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/internal/testbundle"
	"github.com/tomosuai/tomosu/engine/transfer"
)

var t0 = time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)

type env struct {
	key  *testbundle.Key
	inst *Installer
	dir  string
	got  []*bundle.Bundle
	mu   sync.Mutex
}

func newEnv(t *testing.T, mut ...func(*Config)) *env {
	t.Helper()
	e := &env{dir: t.TempDir()}
	e.key = testbundle.NewKey(t, t.TempDir())
	cfg := Config{DataDir: e.dir, Keyring: e.key.Keyring, Now: func() time.Time { return t0 },
		OnInstall: func(b *bundle.Bundle) { e.mu.Lock(); e.got = append(e.got, b); e.mu.Unlock() }}
	for _, m := range mut {
		m(&cfg)
	}
	inst, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.inst = inst
	return e
}

func (e *env) make(t *testing.T, ver string, created time.Time) (data, sig []byte) {
	return testbundle.Make(t, e.key, testbundle.Options{Version: ver, CreatedAt: created})
}

// must(t, want)(call()) checks a call's outcome.
func must(t *testing.T, want Outcome) func(Result, error) Result {
	return func(r Result, err error) Result {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if r.Outcome != want {
			t.Fatalf("outcome %s (%s), want %s", r.Outcome, r.Reason, want)
		}
		return r
	}
}

func TestImportInstallsThenReportsAlreadyCurrent(t *testing.T) {
	e := newEnv(t)
	data, sig := e.make(t, "2026.11.1", t0.Add(-time.Hour))
	r := must(t, Installed)(e.inst.Import(Input{Bundle: data, Signature: sig, Source: "cli"}))
	if r.Version != "2026.11.1" || r.Checks != 1 {
		t.Fatalf("result %+v", r)
	}
	must(t, AlreadyCurrent)(e.inst.Import(Input{Bundle: data, Signature: sig, Source: "ui"}))
	if len(e.got) != 1 {
		t.Fatalf("OnInstall called %d times, want 1", len(e.got))
	}
	b, err := e.inst.LoadActive()
	if err != nil || b.Manifest.Version != "2026.11.1" {
		t.Fatalf("LoadActive: %v %v", b, err)
	}
	st, _ := e.inst.Status()
	if st.Active.Source != "cli" || len(st.Attempts) != 2 || st.LastAttempt().Outcome != AlreadyCurrent {
		t.Fatalf("status %+v", st)
	}
}

func TestImportRejectsBadInputAndKeepsActive(t *testing.T) {
	e := newEnv(t)
	good, goodSig := e.make(t, "v1", t0.Add(-2*time.Hour))
	must(t, Installed)(e.inst.Import(Input{Bundle: good, Signature: goodSig}))

	other := testbundle.NewKey(t, t.TempDir())
	foreign, foreignSig := testbundle.Make(t, other, testbundle.Options{Version: "v2", CreatedAt: t0})
	next, nextSig := e.make(t, "v2", t0.Add(-time.Hour))
	tampered := bytes.Replace(next, []byte("candidate"), []byte("active   "), 1)

	cases := map[string]struct {
		in   Input
		want string
	}{
		"tampered":      {Input{Bundle: tampered, Signature: nextSig}, "does not match"},
		"untrusted key": {Input{Bundle: foreign, Signature: foreignSig}, "untrusted key"},
		"no signature":  {Input{Bundle: next}, "signature is missing"},
		"junk sig":      {Input{Bundle: next, Signature: []byte("nope")}, "signature file is not valid"},
		"empty":         {Input{}, "empty"},
		"bad manifest checksum": {Input{Bundle: next, Signature: nextSig,
			Manifest: manifestFor(t, "x.json", tampered, nextSig, "community", "v2", next)}, "checksum"},
		"manifest mismatch": {Input{Bundle: next, Signature: nextSig,
			Manifest: manifestFor(t, "x.json", next, nextSig, "community", "v9", next)}, "manifest describes"},
	}
	for name, c := range cases {
		r := must(t, Rejected)(e.inst.Import(c.in))
		if !strings.Contains(r.Reason, c.want) {
			t.Errorf("%s: reason %q, want %q", name, r.Reason, c.want)
		}
	}
	st, _ := e.inst.Status()
	if st.Active.Version != "v1" {
		t.Fatalf("active changed to %s after rejects", st.Active.Version)
	}
}

func manifestFor(t *testing.T, name string, data, sig []byte, ch, ver string, digestOf []byte) []byte {
	m := transfer.New(name, data, sig, transfer.BundleInfo{Channel: ch, Version: ver, Digest: bundle.Digest(digestOf)}, t0)
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDowngradeRefusedUnlessAllowed(t *testing.T) {
	e := newEnv(t)
	newer, newerSig := e.make(t, "v2", t0.Add(-time.Hour))
	older, olderSig := e.make(t, "v1", t0.Add(-48*time.Hour))
	must(t, Installed)(e.inst.Import(Input{Bundle: newer, Signature: newerSig}))
	r := must(t, Rejected)(e.inst.Import(Input{Bundle: older, Signature: olderSig}))
	if !strings.Contains(r.Reason, "downgrade") {
		t.Fatal(r.Reason)
	}
	e2 := newEnv(t, func(c *Config) { c.AllowDowngrade = true })
	e2.key = e.key
	e2.inst.cfg.Keyring = e.key.Keyring
	must(t, Installed)(e2.inst.Import(Input{Bundle: newer, Signature: newerSig}))
	must(t, Installed)(e2.inst.Import(Input{Bundle: older, Signature: olderSig}))
}

func TestRollback(t *testing.T) {
	e := newEnv(t)
	must(t, Rejected)(e.inst.Rollback("cli")) // nothing to roll back to
	a, as := e.make(t, "v1", t0.Add(-2*time.Hour))
	b, bs := e.make(t, "v2", t0.Add(-time.Hour))
	must(t, Installed)(e.inst.Import(Input{Bundle: a, Signature: as}))
	must(t, Installed)(e.inst.Import(Input{Bundle: b, Signature: bs}))
	r := must(t, Installed)(e.inst.Rollback("ui"))
	if r.Version != "v1" {
		t.Fatalf("rolled back to %s", r.Version)
	}
	got, _ := e.inst.LoadActive()
	if got.Manifest.Version != "v1" || e.got[len(e.got)-1].Manifest.Version != "v1" {
		t.Fatal("rollback did not take effect")
	}
	st, _ := e.inst.Status()
	if st.Previous.Version != "v2" {
		t.Fatalf("previous %s", st.Previous.Version)
	}
}

func TestProBundlesNeedTheLicense(t *testing.T) {
	lic := &bundle.LicenseBinding{LicenseID: "lic-1", ExpiresAt: t0.Add(30 * 24 * time.Hour)}
	e := newEnv(t)
	data, sig := testbundle.Make(t, e.key, testbundle.Options{Channel: bundle.ChannelPro, Version: "p1", CreatedAt: t0, License: lic})
	must(t, Rejected)(e.inst.Import(Input{Bundle: data, Signature: sig}))

	e.inst.cfg.LicenseID = "lic-1"
	r := must(t, Installed)(e.inst.Import(Input{Bundle: data, Signature: sig}))
	if r.Checks != 2 {
		t.Fatalf("pro carries community+pro, got %d", r.Checks)
	}
	st, _ := e.inst.Status()
	if st.Active.LicenseExpiresAt == nil {
		t.Fatal("license expiry not recorded")
	}
	// Expired.
	e.inst.cfg.Now = func() time.Time { return t0.Add(31 * 24 * time.Hour) }
	data2, sig2 := testbundle.Make(t, e.key, testbundle.Options{Channel: bundle.ChannelPro, Version: "p2", CreatedAt: t0.Add(time.Hour), License: lic})
	r = must(t, Rejected)(e.inst.Import(Input{Bundle: data2, Signature: sig2}))
	if !strings.Contains(r.Reason, "expired") {
		t.Fatal(r.Reason)
	}
}

func TestConcurrentImportsAreSerialized(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		data, sig := e.make(t, "v"+string(rune('a'+i)), t0.Add(time.Duration(i)*time.Minute))
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.inst.Import(Input{Bundle: data, Signature: sig}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if _, err := e.inst.LoadActive(); err != nil {
		t.Fatalf("active bundle corrupt after concurrent imports: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "rules", ".lock")); !os.IsNotExist(err) {
		t.Fatal("lock file left behind")
	}
}

func TestStaleLockIsRecovered(t *testing.T) {
	e := newEnv(t)
	lock := filepath.Join(e.dir, "rules", ".lock")
	os.WriteFile(lock, []byte("99999\n"), 0o644)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(lock, old, old)
	data, sig := e.make(t, "v1", t0)
	must(t, Installed)(e.inst.Import(Input{Bundle: data, Signature: sig}))
}
