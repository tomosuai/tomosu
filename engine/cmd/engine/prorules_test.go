package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/prorules"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Pro rules join the rules every scan uses, and nothing the console shows
// about them holds their detection logic.
func TestProRulesJoinTheRulesAndNeverShowTheirLogic(t *testing.T) {
	dir := t.TempDir()
	kit, err := prorules.NewTestKit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	live := &liveRules{}
	live.set(&ruleSource{version: "community/1", checks: []*rules.Check{{ID: "01.timeout", Name: "Timeout", Kind: rules.KindPreMerge, Tier: rules.TierCommunity, Status: rules.StatusActive}}})
	before, v0 := live.Current()

	pro := prorules.ProChecks(kit.Bundle)
	live.setPro(pro, "pro-test-1")
	all, v1 := live.Current()
	if len(all) != len(before)+1 || v1 != v0+"+pro:pro-test-1" {
		t.Fatalf("current: %d checks, version %s", len(all), v1)
	}

	store, err := graph.Open(filepath.Join(dir, "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	code := codestore.Open(filepath.Join(dir, "idx"), nil)
	recs := book.New(book.Config{Code: code, Rules: live, Store: store, Runtime: func(string) ([]finding.Finding, error) { return nil, nil }})
	c := &console{dataDir: dir, live: live, recs: recs, store: store}
	var found bool
	for _, r := range c.Rules() {
		if r.ID == "08.redis-no-timeout" {
			found = r.Pro
		}
	}
	if !found {
		t.Fatal("the Pro rule is in the catalogue, marked Pro")
	}
	d, err := c.Rule("08.redis-no-timeout")
	if err != nil || d == nil {
		t.Fatalf("rule detail: %v", err)
	}
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "pro-secret-marker") || d.YAML != "" {
		t.Fatal("the rule page shows Pro detection logic")
	}
	if _, err := c.CustomizeRule("08.redis-no-timeout", "test"); err == nil {
		t.Error("a Pro rule cannot be copied")
	}
	// Taking them out leaves the community rules as they were.
	live.setPro(nil, "")
	if after, v := live.Current(); len(after) != len(before) || v != v0 {
		t.Error("without Pro rules the rules are as before")
	}
}
