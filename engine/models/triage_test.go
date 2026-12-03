// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"strings"
	"testing"
)

func TestTriagePromptAndParse(t *testing.T) {
	in := TriageInput{Repo: "acme/api", Reasons: []string{"false-positive", "other"}, Cases: []TriageCase{
		{ID: 1, Rule: "Timeouts", FixKind: "drop-in", Patch: "+ api_key = \"sk-abcdefghijklmnopqrstuvwxyz123456\"\n"},
		{ID: 2, Rule: "Retry", FixKind: "guidance only", Guidance: "add backoff"},
	}}
	_, user := TriagePrompt(in, &Redactor{})
	if strings.Contains(user, "sk-abcdefghijklmnopqrstuvwxyz123456") {
		t.Fatal("secrets in the change are redacted before they are sent")
	}
	if !strings.Contains(user, "### FINDING 2") || !strings.Contains(user, "add backoff") {
		t.Fatalf("prompt: %s", user)
	}
	reply := "```json\n[{\"finding\":1,\"decision\":\"Accept\",\"reason\":\"safe\"},{\"finding\":2,\"decision\":\"reject\",\"reject_reason\":\"False positive\",\"reason\":\"handled\"},{\"finding\":9,\"decision\":\"accept\"},{\"finding\":1,\"decision\":\"reject\"}]\n```"
	got := ParseTriage(reply, in)
	if len(got) != 2 || got[1].Decision != "accept" || got[2].RejectAs != "false-positive" {
		t.Fatalf("parse: %+v", got)
	}
	if ParseTriage("no json here", in) != nil {
		t.Fatal("an unusable reply gives nothing")
	}
}
