// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/graph"
)

const leakExample = "import json\n\n\ndef export_report(rows, path):\n    out = open(path, \"w\")  # expect-finding\n    for row in rows:\n        out.write(json.dumps(row))\n    out.close()\n"
const leakFixed = "import json\n\n\ndef export_report(rows, path):\n    with open(path, \"w\") as out:\n        for row in rows:\n            out.write(json.dumps(row))\n"

func seedPattern(t *testing.T, data string, accepted int) {
	t.Helper()
	mem := agentmem.Open(data, 0)
	var es []agentmem.Entry
	for i := 0; i < 3; i++ {
		es = append(es, agentmem.Entry{Kind: agentmem.KindSuggestion, FindingID: fmt.Sprintf("f-%d", i), Repo: "r", Category: "23",
			CheckID: "ai.23", Pattern: agentmem.PatternKey("23", "File handle leaks on error"), Title: "File handle leaks on error",
			Risk: "Handles leak when a write fails.", Recommendation: "Use a with statement.", Example: leakExample, Fixed: leakFixed, Language: "python"})
	}
	if err := mem.Append(es...); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Create(filepath.Join(data, "reactions.jsonl"))
	for i := 0; i < accepted; i++ {
		b, _ := json.Marshal(graph.Reaction{FindingID: fmt.Sprintf("f-%d", i), CheckID: "ai.23", Reaction: graph.ReactionAccepted, At: time.Now()})
		f.Write(append(b, '\n'))
	}
	f.Close()
}

func TestRulesProposeWritesAShadowRuleThatPassesItsExamples(t *testing.T) {
	data := t.TempDir()
	seedPattern(t, data, 2)
	var calls int
	p := fakeProviderSeq(t, func(body string) string {
		calls++
		if calls == 1 { // too broad: also matches the fixed code
			return `{"target": "call", "condition": "site.callee == \"open\""}`
		}
		if !strings.Contains(body, "failed its examples") {
			return "no feedback"
		}
		return `{"target": "call", "condition": "site.callee == \"open\" && !site.context_manager"}`
	})
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\ndata_dir: %s\nllm:\n%s", data, llmOn(p.URL))), 0o600)
	out, err := cli(t, "rules", "propose", "--config", cfg, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var res struct{ Proposed []proposed }
	decodeFirst(t, out, &res)
	if len(res.Proposed) != 1 || res.Proposed[0].Status != "shadow" || res.Proposed[0].Attempts != 2 {
		t.Fatalf("want one shadow rule after one repair:\n%s", out)
	}
	dir := res.Proposed[0].Dir
	if o, err := cli(t, "rules", "test", dir); err != nil {
		t.Fatalf("the proposed rule must pass rules test: %v\n%s", err, o)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "check.yaml"))
	for _, want := range []string{"status: shadow", "tier: unassigned", "context_manager"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("check.yaml lacks %q:\n%s", want, b)
		}
	}
}

func TestRulesProposeNeedsEnoughAcceptsAndWorksWithoutAModel(t *testing.T) {
	data := t.TempDir()
	seedPattern(t, data, 1)
	out := mustCLI(t, "rules", "propose", "--data-dir", data)
	if !strings.Contains(out, "no pattern has been accepted 2") {
		t.Fatalf("one accept is not enough:\n%s", out)
	}
	out = mustCLI(t, "rules", "propose", "--data-dir", data, "--min", "1")
	if !strings.Contains(out, "candidate") || !strings.Contains(out, "model assist is off") {
		t.Fatalf("without a model a candidate with examples is written:\n%s", out)
	}
}
