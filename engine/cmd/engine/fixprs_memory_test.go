// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"testing"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/fixpr"
)

func TestMergedFixDropsCodeFromAgentMemory(t *testing.T) {
	dir := t.TempDir()
	mem := agentmem.Open(dir, 0)
	if err := mem.Append(
		agentmem.Entry{Kind: agentmem.KindSuggestion, FindingID: "f-merged", Code: "c", Example: "e", Fixed: "x"},
		agentmem.Entry{Kind: agentmem.KindSuggestion, FindingID: "f-closed", Code: "c", Example: "e", Fixed: "x"},
		agentmem.Entry{Kind: agentmem.KindSuggestion, FindingID: "f-open", Code: "c", Example: "e", Fixed: "x"},
	); err != nil {
		t.Fatal(err)
	}
	s := &fixPRService{merged: func(ids map[string]bool) { _, _ = mem.TrimCode(ids) }}
	s.noteMerged([]fixpr.Record{
		{FindingID: "f-merged", State: fixpr.StateMerged},
		{FindingID: "f-closed", State: fixpr.StateClosed},
		{FindingID: "f-open", State: fixpr.StateOpen},
	})
	es, _ := mem.Load()
	for _, e := range es {
		trimmed := e.Code == "" && e.Example == "" && e.Fixed == ""
		if (e.FindingID == "f-merged") != trimmed {
			t.Fatalf("only the merged fix loses its code: %+v", e)
		}
	}
	(&fixPRService{}).noteMerged([]fixpr.Record{{FindingID: "f-open", State: fixpr.StateMerged}}) // no hook: nothing happens
}
