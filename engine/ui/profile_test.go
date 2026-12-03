// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/prorules"
)

type fakePro struct {
	st       prorules.Status
	readable bool
	refresh  int
}

func (f *fakePro) Status() prorules.Status       { return f.st }
func (f *fakePro) Refresh(context.Context) error { f.refresh++; return nil }
func (f *fakePro) Readable() bool                { return f.readable }

func TestProRulesPage(t *testing.T) {
	// Community: what Pro adds and how to get it.
	h, _ := Handler(Config{Runtime: reportRuntime{}, Token: testToken})
	page := getPage(t, h, "/prorules")
	for _, want := range []string{"Pro rules", "What Pro adds", "Sign up for Pro", `href="/pri?back=/prorules"`, ">Community<", `href="/prorules"`} {
		if !strings.Contains(page, want) {
			t.Errorf("community page lacks %q", want)
		}
	}
	// Entitled: the rules in use, by name, with Update now.
	fp := &fakePro{st: prorules.Status{Entitled: true, Active: true, Version: "pro-7", Checks: 1, ExpiresAt: time.Now().Add(72 * time.Hour), LastCheck: time.Now(),
		Rules: []prorules.RuleInfo{{ID: "08.redis-no-timeout", Name: "Redis client without a socket timeout", Category: "08", Prevents: "Requests piling up behind a stalled cache."}}}, readable: true}
	h, _ = Handler(Config{Runtime: reportRuntime{}, Token: testToken, ProRules: fp})
	page = getPage(t, h, "/prorules")
	for _, want := range []string{"1 Pro rule in use", "Version pro-7", "Redis client without a socket timeout", "Requests piling up", `action="/prorules/refresh"`, "Development mode", "stays encrypted"} {
		if !strings.Contains(page, want) {
			t.Errorf("pro page lacks %q", want)
		}
	}
}

func TestProfilePage(t *testing.T) {
	h, _ := Handler(Config{Runtime: reportRuntime{}, Token: testToken})
	page := getPage(t, h, "/profile")
	for _, want := range []string{"Profile", `class="planbadge plan-community"`, "This engine", `href="/profile"`} {
		if !strings.Contains(page, want) {
			t.Errorf("profile lacks %q", want)
		}
	}
}

func TestCloudStripOnAgentMemoryAudit(t *testing.T) {
	fp := &fakePro{st: prorules.Status{Entitled: true, Active: true, Version: "pro-7", Checks: 4, ExpiresAt: time.Now().Add(72 * time.Hour)}}
	h, _ := Handler(Config{Runtime: reportRuntime{}, Token: testToken, ProRules: fp})
	for _, p := range []string{"/agent", "/memory", "/audit"} {
		page := getPage(t, h, p)
		for _, want := range []string{`class="cloudstrip"`, ">Community<", "PRI", "4 in use", `href="/prorules"`} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %q", p, want)
			}
		}
	}
	if !strings.Contains(getPage(t, h, "/agent"), "not sent to your model") {
		t.Error("the Agent page says Pro rule findings stay off the model")
	}
}
