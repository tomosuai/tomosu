// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package registry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/internal/testbundle"
	"github.com/tomosuai/tomosu/engine/transfer"
)

var t0 = time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)

func publish(t *testing.T, dir string, k *testbundle.Key, o testbundle.Options) {
	t.Helper()
	data, sig := testbundle.Make(t, k, o)
	name := "rules-" + string(o.Channel) + "-" + o.Version + ".json"
	os.WriteFile(filepath.Join(dir, name), data, 0o644)
	os.WriteFile(filepath.Join(dir, name+".sig"), sig, 0o644)
}

func TestPullWritesTransferSetAndIsIdempotent(t *testing.T) {
	k := testbundle.NewKey(t, t.TempDir())
	reg := t.TempDir()
	publish(t, reg, k, testbundle.Options{Channel: bundle.ChannelCommunity, Version: "2026.10.0", CreatedAt: t0.Add(-30 * 24 * time.Hour)})
	publish(t, reg, k, testbundle.Options{Channel: bundle.ChannelCommunity, Version: "2026.11.0", CreatedAt: t0})
	srv := httptest.NewServer(DirHandler(reg, "secret-token-123"))
	defer srv.Close()

	out := t.TempDir()
	c := &Client{BaseURL: srv.URL}
	res, err := c.Pull(context.Background(), PullOptions{Channel: "community", OutDir: out, Keyring: k.Keyring})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PullNew || res.Release.Version != "2026.11.0" {
		t.Fatalf("%+v", res)
	}
	m, err := transfer.Read(res.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(out, res.Release.Name))
	if err := m.CheckData(transfer.RoleBundle, data); err != nil {
		t.Fatal(err)
	}
	// Second run: nothing new, even after the transfer job moved the files away.
	os.Remove(res.Manifest)
	res, err = c.Pull(context.Background(), PullOptions{Channel: "community", OutDir: out})
	if err != nil || res.Status != PullUpToDate {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestPullErrorsAreDistinct(t *testing.T) {
	k := testbundle.NewKey(t, t.TempDir())
	reg := t.TempDir()
	lic := &bundle.LicenseBinding{LicenseID: "l", ExpiresAt: t0.Add(time.Hour)}
	publish(t, reg, k, testbundle.Options{Channel: bundle.ChannelPro, Version: "p1", CreatedAt: t0, License: lic})
	srv := httptest.NewServer(DirHandler(reg, "secret-token-123"))
	defer srv.Close()
	ctx := context.Background()

	if _, err := (&Client{BaseURL: srv.URL}).Pull(ctx, PullOptions{Channel: "pro", OutDir: t.TempDir()}); !errors.Is(err, ErrAuth) {
		t.Errorf("no token: %v", err)
	}
	if _, err := (&Client{BaseURL: srv.URL, Token: "wrong"}).Pull(ctx, PullOptions{Channel: "pro", OutDir: t.TempDir()}); !errors.Is(err, ErrAuth) {
		t.Errorf("wrong token: %v", err)
	}
	if res, err := (&Client{BaseURL: srv.URL, Token: "secret-token-123"}).Pull(ctx, PullOptions{Channel: "pro", OutDir: t.TempDir()}); err != nil || res.Status != PullNew {
		t.Errorf("right token: %v", err)
	}
	if _, err := (&Client{BaseURL: srv.URL}).Pull(ctx, PullOptions{Channel: "community", OutDir: t.TempDir()}); !errors.Is(err, ErrNotFound) {
		t.Errorf("empty channel: %v", err)
	}
	if _, err := (&Client{BaseURL: "http://127.0.0.1:1"}).Pull(ctx, PullOptions{Channel: "community", OutDir: t.TempDir()}); !errors.Is(err, ErrNetwork) {
		t.Errorf("unreachable: %v", err)
	}
	other := testbundle.NewKey(t, t.TempDir())
	if _, err := (&Client{BaseURL: srv.URL, Token: "secret-token-123"}).Pull(ctx, PullOptions{Channel: "pro", OutDir: t.TempDir(), Keyring: other.Keyring}); !errors.Is(err, ErrIntegrity) {
		t.Errorf("untrusted signer: %v", err)
	}
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "expired", http.StatusForbidden)
	}))
	defer forbidden.Close()
	if _, err := (&Client{BaseURL: forbidden.URL}).Pull(ctx, PullOptions{Channel: "pro", OutDir: t.TempDir()}); !errors.Is(err, ErrLicense) {
		t.Errorf("forbidden: %v", err)
	}
}

func TestPullRejectsLyingRegistry(t *testing.T) {
	k := testbundle.NewKey(t, t.TempDir())
	reg := t.TempDir()
	publish(t, reg, k, testbundle.Options{Channel: bundle.ChannelCommunity, Version: "v1", CreatedAt: t0})
	inner := DirHandler(reg, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/channels/community/latest" {
			json.NewEncoder(w).Encode(Release{Channel: "community", Version: "v1", Digest: "00", Name: "rules-community-v1.json",
				BundleURL: "v1/files/rules-community-v1.json", SignatureURL: "v1/files/rules-community-v1.json.sig"})
			return
		}
		inner.ServeHTTP(w, r)
	}))
	defer srv.Close()
	out := t.TempDir()
	if _, err := (&Client{BaseURL: srv.URL}).Pull(context.Background(), PullOptions{Channel: "community", OutDir: out}); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("want integrity error, got %v", err)
	}
	if ents, _ := os.ReadDir(out); len(ents) != 0 {
		t.Fatal("nothing may be written when verification fails")
	}
}

func TestBaseURLWithPath(t *testing.T) {
	k := testbundle.NewKey(t, t.TempDir())
	reg := t.TempDir()
	publish(t, reg, k, testbundle.Options{Channel: bundle.ChannelCommunity, Version: "v1", CreatedAt: t0})
	mux := http.NewServeMux()
	mux.Handle("/rules/", http.StripPrefix("/rules", DirHandler(reg, "")))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if _, err := (&Client{BaseURL: srv.URL + "/rules"}).Pull(context.Background(), PullOptions{Channel: "community", OutDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
}
