// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

var cats = []Category{
	{ID: "13", Name: "Database Performance", Prevents: "Queries that scale with the data."},
	{ID: "01", Name: "Stability", Prevents: "A slow dependency cascading into an outage."},
}

func input() ReviewInput {
	return ReviewInput{
		Language: "python", Path: "svc/a.py", Imports: "import requests",
		Function:   "def f(u):\n    r = requests.get(u)\n    return r\n",
		Categories: cats,
	}
}

func TestReviewPromptListsTheCategoriesInOrderAndNumbersTheCode(t *testing.T) {
	system, user := ReviewPrompt(input())
	i1, i13 := strings.Index(system, "- 01 Stability"), strings.Index(system, "- 13 Database Performance")
	if i1 < 0 || i13 < 0 || i1 > i13 {
		t.Fatalf("categories must be listed in id order:\n%s", system)
	}
	if !strings.Contains(system, "taxonomy, not a checklist") || !strings.Contains(system, "At most 3 items") {
		t.Errorf("the instruction is missing its key sentences:\n%s", system)
	}
	for _, want := range []string{"Language: python", "File: svc/a.py", "import requests", "1: def f(u):", "2:     r = requests.get(u)"} {
		if !strings.Contains(user, want) {
			t.Errorf("the user message lacks %q:\n%s", want, user)
		}
	}
	a1, _ := ReviewPrompt(input())
	if a1 != system {
		t.Error("the same input must give the same prompt")
	}
}

func TestReviewPromptRedactsSecretsAndCarriesNoLogic(t *testing.T) {
	in := input()
	in.Function = "def f():\n    api_key = \"supersecretvalue123\"\n    return key('sk-abcdefghijklmnopqrstuvwx')\n"
	system, user := ReviewPrompt(in)
	if strings.Contains(user, "supersecretvalue123") || strings.Contains(user, "sk-abcdefghijklmnopqrstuvwx") {
		t.Fatalf("a secret reached the prompt:\n%s", user)
	}
	if !strings.Contains(user, "<redacted") {
		t.Errorf("secrets should be replaced:\n%s", user)
	}
	// There is no way to put a check's logic in: the input has no such field.
	if strings.Contains(system+user, "condition") || strings.Contains(system+user, "weight") {
		t.Error("detection logic vocabulary in the prompt")
	}
}

func TestParseSuggestionsKeepsOnlyWhatIsValid(t *testing.T) {
	in := input() // function has 3 lines
	cases := []struct {
		name, reply string
		want        int
		err         bool
	}{
		{"plain array", `[{"category":"01","line":2,"title":"t","risk":"r","recommendation":"x"}]`, 1, false},
		{"fenced with prose", "Here you go:\n```json\n[{\"category\":\"01\",\"line\":2,\"title\":\"t\",\"risk\":\"r\",\"recommendation\":\"x\"}]\n```", 1, false},
		{"empty array", `[]`, 0, false},
		{"category is case-insensitive and trimmed", `[{"category":" 01 ","line":1,"title":"t","risk":"r","recommendation":"x"}]`, 1, false},
		{"unknown category", `[{"category":"99","line":2,"title":"t","risk":"r","recommendation":"x"}]`, 0, false},
		{"line below range", `[{"category":"01","line":0,"title":"t","risk":"r","recommendation":"x"}]`, 0, false},
		{"line above range", `[{"category":"01","line":4,"title":"t","risk":"r","recommendation":"x"}]`, 0, false},
		{"missing recommendation", `[{"category":"01","line":2,"title":"t","risk":"r"}]`, 0, false},
		{"duplicates collapse", `[{"category":"01","line":2,"title":"T","risk":"r","recommendation":"x"},{"category":"01","line":2,"title":"t","risk":"r2","recommendation":"x"}]`, 1, false},
		{"capped at three", `[` + strings.Repeat(`{"category":"01","line":1,"title":"a","risk":"r","recommendation":"x"},`, 0) +
			`{"category":"01","line":1,"title":"a","risk":"r","recommendation":"x"},{"category":"01","line":2,"title":"b","risk":"r","recommendation":"x"},` +
			`{"category":"13","line":2,"title":"c","risk":"r","recommendation":"x"},{"category":"13","line":3,"title":"d","risk":"r","recommendation":"x"}]`, 3, false},
		{"not json", `I found no problems.`, 0, true},
		{"broken json", `[{"category":`, 0, true},
	}
	for _, tc := range cases {
		got, err := ParseSuggestions(tc.reply, in)
		if (err != nil) != tc.err || len(got) != tc.want {
			t.Errorf("%s: got %d suggestions, err=%v; want %d, err=%v", tc.name, len(got), err, tc.want, tc.err)
		}
	}
}

func TestParseSuggestionsCleansAndCapsText(t *testing.T) {
	long := strings.Repeat("é", 2000)
	reply := `[{"category":"01","line":2,"title":"` + "a\\u0000b\\n  c" + `","risk":"` + long + `","recommendation":"ok"}]`
	got, err := ParseSuggestions(reply, input())
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].Title != "ab c" {
		t.Errorf("control characters must go and whitespace collapse, got %q", got[0].Title)
	}
	if n := utf8.RuneCountInString(got[0].Risk); n != maxTextRunes || !utf8.ValidString(got[0].Risk) {
		t.Errorf("long text must be cut to %d runes without breaking one, got %d", maxTextRunes, n)
	}
}

func TestReviewIsOffWithoutAProviderAndSendsNothing(t *testing.T) {
	if _, err := Review(context.Background(), Config{}, input(), nil); err == nil || !strings.Contains(err.Error(), "off") {
		t.Fatalf("want ErrOff, got %v", err)
	}
}

func TestKeyEnvNamesTheProvidersUsualVariable(t *testing.T) {
	if KeyEnv(" OpenAI ") != "OPENAI_API_KEY" || KeyEnv("openai-compatible") != "" {
		t.Fatal("KeyEnv")
	}
}

func TestReviewKeepsTheAgentsSeverity(t *testing.T) {
	if normSeverity(" High ") != "high" || normSeverity("severe") != "" || normSeverity("") != "" {
		t.Fatal("severity must be critical, high, low or empty")
	}
	system, _ := ReviewBatchPrompt(ReviewBatchInput{Categories: []Category{{ID: "01", Name: "Timeouts"}}})
	if !strings.Contains(system, `"severity": "critical|high|low"`) {
		t.Fatal("the review asks for a severity")
	}
}
