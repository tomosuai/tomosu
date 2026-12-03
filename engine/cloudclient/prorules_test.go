// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/prorules"
)

func TestProRulesUseTheLicenseKeyOnlyWithoutASignIn(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	refuse := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/rules/pro" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		if refuse {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"invalid_license_key"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "install_limit", "max_installs": 10})
	}))
	defer srv.Close()

	// No sign-in and no key: nothing is asked.
	l, st := newLink(t, srv, Options{})
	if l.ProEntitled() || l.ProSource() != "" {
		t.Fatal("entitled with nothing set")
	}
	if r, err := l.ProRules(context.Background(), prorules.Request{InstallKey: "k"}); err != nil || r.Status != prorules.AnswerNotEntitled || len(auths) != 0 {
		t.Fatalf("asked without a sign-in or key: %v %v", r, err)
	}

	// A license key: sent as "License <key>", never as a bearer token.
	l.cfg.LicenseKey = "tmsk_test"
	if !l.ProEntitled() || l.ProSource() != ProSourceLicense {
		t.Fatal("license key not used")
	}
	r, err := l.ProRules(context.Background(), prorules.Request{InstallKey: "k"})
	if err != nil || r.Status != prorules.AnswerInstallLimit || r.MaxInstalls != 10 {
		t.Fatalf("license answer: %+v %v", r, err)
	}
	if auths[len(auths)-1] != "License tmsk_test" {
		t.Fatalf("header %q", auths[len(auths)-1])
	}

	// A refused key gives the exact fix and never signs anyone out.
	refuse = true
	if _, err := l.ProRules(context.Background(), prorules.Request{InstallKey: "k"}); !errors.Is(err, ErrLicenseRefused) {
		t.Fatalf("refused key: %v", err)
	}
	refuse = false

	// A sign-in wins: its token is used, not the key.
	_ = st.SaveSession(Session{CloudURL: srv.URL, Token: "tok", InstallID: "i", ExpiresAt: time.Now().Add(time.Hour), Plan: PlanPro})
	if l.ProSource() != ProSourceSignIn {
		t.Fatalf("source %q", l.ProSource())
	}
	if _, err := l.ProRules(context.Background(), prorules.Request{InstallKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if auths[len(auths)-1] != "Bearer tok" {
		t.Fatalf("with a sign-in the header was %q", auths[len(auths)-1])
	}
}
