// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package redact

import (
	"strings"
	"testing"
)

func TestTemplateRemovesPersonalAndSecretValues(t *testing.T) {
	in := `charge failed for jane.doe@example.com order 88123 card "4111 1111 1111 1111" from 10.2.3.4:8080 ` +
		`id=3f9a2b7c-1d2e-4f5a-8b9c-0d1e2f3a4b5c trace=4bf92f3577b34da6a3ce929d0e0e4736 token=sk-live-abc123 ` +
		`url=https://api.example.com/v1/pay?user=jane&key=zzz amount 12.50 Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJlZGF0YQ`
	got := Template(in)
	for _, leak := range []string{"jane", "example.com", "88123", "4111", "10.2.3.4", "3f9a2b7c", "4bf92f35", "sk-live", "zzz", "12.50", "eyJ"} {
		if strings.Contains(got, leak) {
			t.Errorf("template leaks %q: %s", leak, got)
		}
	}
	for _, keep := range []string{"charge failed for", "<email>", "order <num>", "<ip>", "<uuid>"} {
		if !strings.Contains(got, keep) {
			t.Errorf("template lost %q: %s", keep, got)
		}
	}
}

func TestSameShapeSameTemplate(t *testing.T) {
	a := Template("user 17 not found after 3 attempts")
	b := Template("user 90210 not found after 12 attempts")
	if a != b || a != "user <num> not found after <num> attempts" {
		t.Fatalf("%q vs %q", a, b)
	}
}

func TestSQLAndURL(t *testing.T) {
	if got := SQL("SELECT * FROM users WHERE email = 'a@b.c' AND id IN (1, 2, 3) LIMIT 10"); got != "SELECT * FROM users WHERE email = ? AND id IN (?) LIMIT ?" {
		t.Errorf("sql %q", got)
	}
	if got := URL("https://user:pw@api.example.com/v1/pay?card=4111#x"); got != "https://api.example.com/v1/pay" {
		t.Errorf("url %q", got)
	}
}

func TestLength(t *testing.T) {
	if len(Template(strings.Repeat("word ", 1000))) > MaxLen+3 {
		t.Error("not truncated")
	}
}
