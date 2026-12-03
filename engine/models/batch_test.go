// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEstimateTokensRoundsUp(t *testing.T) {
	for in, want := range map[string]int{"": 0, "a": 1, "abc": 1, "abcd": 2, "abcdef": 2, "abcdefg": 3} {
		if got := EstimateTokens(in); got != want {
			t.Errorf("EstimateTokens(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestPackStartsANewBatchWhenTheNextItemWouldNotFit(t *testing.T) {
	id := func(n int) int { return n }
	cases := []struct {
		name        string
		items       []int
		overhead    int
		budget      int
		wantBatches [][]int
		wantTooBig  []int
	}{
		{"empty", nil, 10, 100, nil, nil},
		{"all fit in one", []int{10, 20, 30}, 10, 100, [][]int{{10, 20, 30}}, nil},
		{"exact fit stays together", []int{45, 45}, 10, 100, [][]int{{45, 45}}, nil},
		{"one over starts a new batch", []int{45, 46}, 10, 100, [][]int{{45}, {46}}, nil},
		{"order is kept across batches", []int{50, 50, 50, 50, 50}, 0, 100, [][]int{{50, 50}, {50, 50}, {50}}, nil},
		{"an item too big alone is reported, not sent", []int{30, 95, 30}, 10, 100, [][]int{{30, 30}}, []int{95}},
		{"big item does not break the neighbours' batch", []int{40, 500, 40}, 10, 100, [][]int{{40, 40}}, []int{500}},
		{"the overhead counts", []int{91}, 10, 100, nil, []int{91}},
		{"a huge budget gives one batch", []int{1, 2, 3, 4, 5}, 0, 1 << 30, [][]int{{1, 2, 3, 4, 5}}, nil},
	}
	for _, tc := range cases {
		batches, tooBig := Pack(tc.items, id, tc.overhead, tc.budget)
		if !reflect.DeepEqual(batches, tc.wantBatches) || !reflect.DeepEqual(tooBig, tc.wantTooBig) {
			t.Errorf("%s: got batches %v tooBig %v, want %v / %v", tc.name, batches, tooBig, tc.wantBatches, tc.wantTooBig)
		}
	}
}

func TestPackNeverExceedsTheBudgetAndNeverLosesAnItem(t *testing.T) {
	var items []int
	for i := 1; i <= 200; i++ {
		items = append(items, (i*37)%90+5)
	}
	const overhead, budget = 20, 150
	batches, tooBig := Pack(items, func(n int) int { return n }, overhead, budget)
	total := len(tooBig)
	for _, b := range batches {
		sum := overhead
		for _, n := range b {
			sum += n
		}
		if sum > budget || len(b) == 0 {
			t.Fatalf("batch %v has size %d (budget %d) or is empty", b, sum, budget)
		}
		total += len(b)
	}
	if total != len(items) {
		t.Fatalf("%d items went in, %d came out", len(items), total)
	}
}

func TestOutputBudgetStaysInRange(t *testing.T) {
	for in, want := range map[int]int{0: minOutputTokens, 5000: 5000, 100000: maxOutputTokens} {
		if got := outputBudget(in); got != want {
			t.Errorf("outputBudget(%d) = %d, want %d", in, got, want)
		}
	}
}

// --- batched review ---

func batchInput() ReviewBatchInput {
	return ReviewBatchInput{
		Functions: []ReviewFunction{
			{ID: 1, Language: "python", Path: "a.py", Imports: "import requests", Function: "def a():\n    return 1\n    # three lines\n"},
			{ID: 2, Language: "python", Path: "b.py", Function: "def b():\n    return 2\n"},
		},
		Categories: []Category{{ID: "01", Name: "Stability", Prevents: "outages"}},
	}
}

func TestReviewBatchPromptHasEveryFunctionOnceWithItsOwnNumbering(t *testing.T) {
	system, user := ReviewBatchPrompt(batchInput())
	if !strings.Contains(system, `"function": <the function number>`) || !strings.Contains(system, "per function") {
		t.Errorf("the instruction must ask for a function number:\n%s", system)
	}
	for _, want := range []string{"### FUNCTION 1", "### FUNCTION 2", "File: a.py", "File: b.py", "1: def a():", "1: def b():", "2:     return 2"} {
		if strings.Count(user, want) != 1 {
			t.Errorf("want %q exactly once in:\n%s", want, user)
		}
	}
	if strings.Index(user, "### FUNCTION 1") > strings.Index(user, "### FUNCTION 2") {
		t.Error("functions must keep their order")
	}
}

func TestParseBatchSuggestionsChecksEachItemAgainstItsOwnFunction(t *testing.T) {
	in := batchInput() // function 1 has 3 lines, function 2 has 2
	item := func(fn, line int, title string) string {
		return fmt.Sprintf(`{"function":%d,"category":"01","line":%d,"title":%q,"risk":"r","recommendation":"x"}`, fn, line, title)
	}
	reply := "[" + strings.Join([]string{
		item(1, 3, "ok in 1"),
		item(2, 3, "line 3 does not exist in function 2"),
		item(2, 2, "ok in 2"),
		item(9, 1, "no such function"),
		item(0, 1, "no function given in a multi-function request"),
	}, ",") + "]"
	got, err := ParseBatchSuggestions(reply, in)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, g := range got {
		titles = append(titles, fmt.Sprintf("%d:%s", g.Function, g.Title))
	}
	want := []string{"1:ok in 1", "2:ok in 2"}
	if !reflect.DeepEqual(titles, want) {
		t.Fatalf("got %v, want %v", titles, want)
	}
}

func TestParseBatchSuggestionsCapsPerFunctionNotPerRequest(t *testing.T) {
	var items []string
	for fn := 1; fn <= 2; fn++ {
		for i := 0; i < 5; i++ {
			items = append(items, fmt.Sprintf(`{"function":%d,"category":"01","line":1,"title":"t%d","risk":"r","recommendation":"x"}`, fn, i))
		}
	}
	got, _ := ParseBatchSuggestions("["+strings.Join(items, ",")+"]", batchInput())
	if len(got) != 2*MaxSuggestions {
		t.Fatalf("want %d items (3 per function), got %d", 2*MaxSuggestions, len(got))
	}
}

func TestReviewBatchSendsOneRequestForAllFunctions(t *testing.T) {
	var hits int32
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		reply, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": `[{"function":2,"category":"01","line":1,"title":"t","risk":"r","recommendation":"x"}]`}}}})
		w.Write(reply)
	}))
	defer srv.Close()
	got, err := ReviewBatch(context.Background(), Config{Provider: OpenAICompatible, Model: "m", BaseURL: srv.URL}, batchInput(), nil)
	if err != nil || len(got) != 1 || got[0].Function != 2 {
		t.Fatalf("%v %v", got, err)
	}
	if hits != 1 || !strings.Contains(body, "FUNCTION 1") || !strings.Contains(body, "FUNCTION 2") {
		t.Fatalf("both functions must travel in one request; hits=%d", hits)
	}
}

// --- batched drafts ---

func draftBatchInput() DraftBatchInput {
	p := Problem{Category: "21 Error-Handling", CategoryNote: "errors that mean what they say", CheckName: "Timezone", Risk: "naive time", Guidance: "pass tz", BehaviorNote: "aware"}
	return DraftBatchInput{Functions: []DraftFunction{
		{ID: 1, Language: "python", Imports: "import requests", Function: "def a():\n    api_key = \"real-secret-value-123\"\n    return 1\n", Problems: []Problem{p, {CheckName: "Second problem in the same function"}}},
		{ID: 2, Language: "python", Function: "def b():\n    return 2\n", Problems: []Problem{p}},
	}}
}

func TestDraftBatchPromptListsEachFunctionOnceWithAllItsProblems(t *testing.T) {
	system, user := DraftBatchPrompt(draftBatchInput(), &Redactor{})
	if !strings.Contains(system, "=== FUNCTION 3 ===") || !strings.Contains(system, "parameters") {
		t.Errorf("the instruction must show the reply format and keep the rules:\n%s", system)
	}
	for _, want := range []string{"=== FUNCTION 1 ===", "=== FUNCTION 2 ===", "2. Second problem in the same function", "def a():", "def b():"} {
		if strings.Count(user, want) != 1 {
			t.Errorf("want %q exactly once in:\n%s", want, user)
		}
	}
	// Each function lists its own problems, numbered from 1.
	if strings.Count(user, "1. Timezone") != 2 {
		t.Errorf("both functions list the Timezone problem as their first:\n%s", user)
	}
	if strings.Contains(user, "real-secret-value-123") {
		t.Errorf("a secret reached the prompt:\n%s", user)
	}
}

func TestParseDraftsIsStrictAboutWhichBlocksCount(t *testing.T) {
	block := func(id int, code string) string {
		return fmt.Sprintf("=== FUNCTION %d ===\n```python\n%s\n```\n", id, code)
	}
	cases := []struct {
		name  string
		reply string
		ids   []int
		want  map[int]string
	}{
		{"both", block(1, "A") + block(2, "B"), []int{1, 2}, map[int]string{1: "A", 2: "B"}},
		{"prose around", "Sure!\n" + block(1, "A") + "Done.\n" + block(2, "B"), []int{1, 2}, map[int]string{1: "A", 2: "B"}},
		{"one missing", block(2, "B"), []int{1, 2}, map[int]string{2: "B"}},
		{"unknown id ignored", block(1, "A") + block(7, "X"), []int{1, 2}, map[int]string{1: "A"}},
		{"duplicate: first wins", block(1, "A") + block(1, "A2"), []int{1}, map[int]string{1: "A"}},
		{"marker without code", "=== FUNCTION 1 ===\nno code here\n" + block(2, "B"), []int{1, 2}, map[int]string{2: "B"}},
		{"single function, no marker", "```python\nA\n```", []int{1}, map[int]string{1: "A"}},
		{"several functions, no markers", "```python\nA\n```", []int{1, 2}, map[int]string{}},
	}
	for _, tc := range cases {
		if got := ParseDrafts(tc.reply, tc.ids); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDraftBatchRestoresSecretsPerFunctionAndDropsLeftovers(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		content := "=== FUNCTION 1 ===\n```python\ndef a():\n    api_key = \"<redacted:1>\"\n    return 10\n```\n" +
			"=== FUNCTION 2 ===\n```python\ndef b():\n    token = \"<redacted:9>\"\n    return 20\n```\n"
		reply, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}}}})
		w.Write(reply)
	}))
	defer srv.Close()
	got, err := DraftBatch(context.Background(), Config{Provider: OpenAICompatible, Model: "m", BaseURL: srv.URL}, draftBatchInput(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "real-secret-value-123") {
		t.Fatal("the secret was sent to the model")
	}
	if !strings.Contains(got[1], `api_key = "real-secret-value-123"`) || HasPlaceholder(got[1]) {
		t.Errorf("function 1 must get its real value back:\n%s", got[1])
	}
	if _, ok := got[2]; ok {
		t.Errorf("function 2 carries a placeholder that is not ours and must be dropped, got:\n%s", got[2])
	}
}

func TestDraftCostCountsTheReplyAndEveryProblem(t *testing.T) {
	f := draftBatchInput().Functions[0]
	one := f
	one.Problems = f.Problems[:1]
	if DraftFunctionCost(f) <= DraftFunctionCost(one) {
		t.Error("more problems must cost more")
	}
	small := DraftFunction{ID: 1, Function: strings.Repeat("x", 300)}
	if got := DraftFunctionCost(small); got < 2*EstimateTokens(small.Function) {
		t.Errorf("the reply repeats the function, so it counts twice; cost %d", got)
	}
	if DraftOverhead() <= 0 || ReviewOverhead(nil) <= 0 {
		t.Error("the instructions have a size")
	}
}
