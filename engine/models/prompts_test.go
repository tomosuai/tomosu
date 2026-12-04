// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"testing"
)

func TestProPromptWrapsOrReplacesOnlyItsOwnCall(t *testing.T) {
	defer SetPromptOverrides(nil)
	SetPromptOverrides(nil)
	open, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{})
	openDraft, _ := DraftBatchPrompt(DraftBatchInput{}, &Redactor{})
	openReview, _ := ReviewBatchPrompt(ReviewBatchInput{})
	openOne, _ := Prompt(DraftInput{})

	SetPromptOverrides(map[string]string{"validate": "PRO FIRST\n{{default}}\nPRO LAST"})
	if !ProPromptsActive() {
		t.Fatal("not active")
	}
	if got, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{}); got != "PRO FIRST\n"+open+"\nPRO LAST" {
		t.Fatalf("{{default}} must be the open prompt: %q", got)
	}
	if got, _ := DraftBatchPrompt(DraftBatchInput{}, &Redactor{}); got != openDraft {
		t.Fatal("a validate prompt changed draftbatch")
	}

	SetPromptOverrides(map[string]string{"validate": "ONLY THIS", "draftbatch": "D {{default}}", "review": "R {{default}}", "draft": "O {{default}}", "unknown": "x", "": "y"})
	if got, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{}); got != "ONLY THIS" {
		t.Fatalf("without {{default}} it replaces: %q", got)
	}
	if got, _ := DraftBatchPrompt(DraftBatchInput{}, &Redactor{}); got != "D "+openDraft {
		t.Fatalf("draftbatch: %q", got)
	}
	if got, _ := ReviewBatchPrompt(ReviewBatchInput{}); got != "R "+openReview {
		t.Fatalf("review: %q", got)
	}
	if got, _ := Prompt(DraftInput{}); got != "O "+openOne {
		t.Fatalf("draft: %q", got)
	}

	// Taking them out (expiry, free install) restores the open prompts exactly.
	SetPromptOverrides(nil)
	if got, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{}); got != open || ProPromptsActive() {
		t.Fatal("open prompt not restored")
	}
	SetPromptOverrides(map[string]string{"validate": "   "})
	if ProPromptsActive() {
		t.Fatal("an empty prompt must be ignored")
	}
}

func TestFirstProPromptNoteOnce(t *testing.T) {
	defer SetPromptOverrides(nil)
	defer OnFirstProPrompt(nil)
	n := 0
	OnFirstProPrompt(func() { n++ })
	SetPromptOverrides(nil)
	ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{})
	if n != 0 {
		t.Fatal("note without Pro prompts")
	}
	SetPromptOverrides(map[string]string{"validate": "{{default}} x", "review": "{{default}} y"})
	ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{})
	ReviewBatchPrompt(ReviewBatchInput{})
	if n != 1 {
		t.Fatalf("note shown %d times", n)
	}
}
