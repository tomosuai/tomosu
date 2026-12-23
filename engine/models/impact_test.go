// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"strings"
	"testing"
)

func TestParseImpactKeepsOnlyWhatItCanBackUp(t *testing.T) {
	in := ImpactInput{Findings: []ImpactFinding{{ID: 1, Name: "Unbounded uploads", Risk: "Up to 20 files are copied.", Component: "/homework"}, {ID: 2, Name: "Race"}}}
	got := ParseImpact("```json\n"+`[
{"aspect":"scalability","text":"Uploading 20 files at /homework stalls everyone.","findings":[1]},
{"aspect":"scalability","text":"Fixing this makes it 3x faster.","findings":[1]},
{"aspect":"reliability","text":"Orders are lost.","findings":[9]},
{"aspect":"reliability","text":"No source.","findings":[]},
{"aspect":"security","text":"Off topic.","findings":[2]},
{"aspect":"Reliability","text":"A double click saves work twice.","findings":[2]}]`+"\n```", in)
	if len(got) != 2 || !strings.Contains(got[0].Text, "20 files") || got[1].Aspect != "reliability" {
		t.Fatalf("kept: %+v", got)
	}
	if ParseImpact("No recorded draft for this function.", in) != nil {
		t.Error("an unusable reply is no claims")
	}
}

func TestImpactPromptHidesSecrets(t *testing.T) {
	_, user := ImpactPrompt(ImpactInput{Findings: []ImpactFinding{{ID: 1, Name: "Key in code", Risk: `password = "hunter2hunter2hunter2"`, Indirect: true}}}, &Redactor{})
	if strings.Contains(user, "hunter2") || !strings.Contains(user, "through releases") {
		t.Fatalf("prompt:\n%s", user)
	}
}
