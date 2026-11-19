package models

import (
	"strings"
	"testing"
)

func TestProPromptWrapsOrReplacesTheOpenOne(t *testing.T) {
	defer SetPromptOverrides(nil)
	open, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{})

	SetPromptOverrides(nil)
	if again, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{}); again != open {
		t.Fatal("with no override the open prompt must be unchanged")
	}

	SetPromptOverrides(map[string]string{"validate": "PRO FIRST\n{{default}}\nPRO LAST"})
	wrapped, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{})
	if wrapped != "PRO FIRST\n"+open+"\nPRO LAST" {
		t.Fatalf("{{default}} must be replaced by the open prompt: %q", wrapped)
	}

	SetPromptOverrides(map[string]string{"validate": "ONLY THIS"})
	if only, _ := ValidateBatchPrompt(ValidateBatchInput{}, &Redactor{}); only != "ONLY THIS" {
		t.Fatalf("an override without {{default}} replaces the open prompt: %q", only)
	}

	// Other calls are not touched by a prompt meant for validate.
	SetPromptOverrides(map[string]string{"validate": "x"})
	d, _ := DraftBatchPrompt(DraftBatchInput{}, &Redactor{})
	if strings.Contains(d, "x") && d == "x" {
		t.Fatal("an override must only apply to its own call")
	}
}
