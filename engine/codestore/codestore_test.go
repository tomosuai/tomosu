// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package codestore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexpack"
)

func write(t *testing.T, dir, name string, idx indexer.Index, mod time.Time) {
	t.Helper()
	idx.SchemaVersion = indexer.SchemaVersion
	b, _ := json.Marshal(idx)
	p := filepath.Join(dir, name)
	os.WriteFile(p, b, 0o644)
	os.Chtimes(p, mod, mod)
}

func TestResolve(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write(t, dir, "shop-old.json", indexer.Index{Repo: "github.com/acme/shop", Commit: "1111111aaaa", Version: "1.4.0"}, now.Add(-time.Hour))
	write(t, dir, "shop-new.json", indexer.Index{Repo: "github.com/acme/shop", Commit: "2222222bbbb"}, now)
	write(t, dir, "mono.json", indexer.Index{Repo: "github.com/acme/monorepo", Commit: "3333333", Services: []string{"payments", "ledger"}}, now)
	os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644)
	s := Open(dir, map[string]string{"web": "github.com/acme/shop"})
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		svc, ver, wantCommit, match string
	}{
		{"shop", "1111111", "1111111aaaa", "commit"},
		{"shop", "v1.4.0", "1111111aaaa", "version"},
		{"shop", "latest", "2222222bbbb", "latest"},
		{"shop", "", "2222222bbbb", "latest"},
		{"payments", "3333333", "3333333", "commit"},
		{"web", "2222222", "2222222bbbb", "commit"},
	}
	for _, c := range cases {
		r := s.Resolve(c.svc, c.ver)
		if r.Entry == nil || r.Entry.Commit != c.wantCommit || r.Match != c.match {
			t.Errorf("%s@%s: %+v", c.svc, c.ver, r)
		}
		if c.match == "latest" && r.Factor >= 1 {
			t.Errorf("%s@%s: latest must lower confidence", c.svc, c.ver)
		}
	}
	// Never guess: an unknown service gets no index even though indexes exist.
	if r := s.Resolve("checkout-worker", "1111111"); r.Entry != nil {
		t.Errorf("guessed %+v", r.Entry)
	}
	if sum := s.Summary(); len(sum.Indexes) != 3 || sum.Errors["broken.json"] == "" {
		t.Errorf("summary %+v", sum)
	}
}

func TestLoadsPackagesOnce(t *testing.T) {
	dir := t.TempDir()
	idx := &indexer.Index{SchemaVersion: indexer.SchemaVersion, Repo: "github.com/acme/shop", Commit: "4444444cccc"}
	if _, _, err := indexpack.Write(dir, idx, nil, "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	// A compressed index with no manifest loads too.
	other := *idx
	other.Commit = "5555555dddd"
	data, _, _ := indexpack.Pack(&other, nil, "test", time.Now())
	os.WriteFile(filepath.Join(dir, "loose.json.gz"), data, 0o644)
	s := Open(dir, nil)
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	sum := s.Summary()
	if len(sum.Indexes) != 2 || len(sum.Errors) != 0 {
		t.Fatalf("summary = %+v", sum)
	}
	if r := s.Resolve("shop", "4444444"); r.Match != "commit" {
		t.Errorf("resolve = %+v", r)
	}
	// Requiring signatures drops the unsigned packages on the next load.
	s2 := Open(dir, nil)
	s2.SetVerify(indexpack.Options{RequireSigned: true})
	s2.Reload()
	if sum := s2.Summary(); len(sum.Indexes) != 0 || len(sum.Errors) != 2 {
		t.Errorf("signed-only summary = %+v", sum)
	}
}

// A service recognised as third-party software (from its spans) is not
// reported as missing an index, but an index built for it still wins.
func TestThirdPartyServices(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "bot.json", indexer.Index{Repo: "github.com/acme/bot", Commit: "4444444", Services: []string{"support-bot"}}, time.Now())
	s := Open(dir, nil)
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if r := s.Resolve("litellm-proxy", ""); r.ThirdParty != "" || r.Entry != nil {
		t.Fatalf("before any span: %+v", r)
	}
	sw := ThirdPartyScope("litellm")
	if sw != "LiteLLM Proxy" || ThirdPartyScope("opentelemetry.instrumentation.fastapi") != "" {
		t.Fatalf("scope lookup: %q", sw)
	}
	s.MarkThirdParty("litellm-proxy", sw)
	r := s.Resolve("litellm-proxy", "")
	if r.Entry != nil || r.ThirdParty != "LiteLLM Proxy" || !strings.Contains(r.Reason, "no code index needed") {
		t.Errorf("third-party: %+v", r)
	}
	// Marked by mistake (an app emitting LiteLLM spans itself): its own index is used.
	s.MarkThirdParty("support-bot", sw)
	if r := s.Resolve("support-bot", "4444444"); r.Entry == nil || r.ThirdParty != "" {
		t.Errorf("indexed service: %+v", r)
	}
}
