package main

// The model-assist benchmark (CLAUDE.md §6.4d, bench/llm). It scans the demo
// shop and a fixture with planted problems no rule detects, with a replay
// provider that answers from bench/llm/recorded.json, and checks the pass
// bars for each case plus the guarantees that hold whatever the model says.
// `make eval-live` runs the same scan against your own model.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/rules"
)

type recording struct {
	Validate map[string][]map[string]any `json:"validate"`
	Draft    map[string]string           `json:"draft"`
	Review   map[string][]map[string]any `json:"review"`
	Planted  []struct{ File, Function, Category string }
}

var defName = regexp.MustCompile(`(?m)^\s*(?:\d+: )?(?:async\s+)?def\s+(\w+)\s*\(`)

// blocks splits a request's user message on a block marker and returns, per
// block number, the block text.
func blocks(user string, marker *regexp.Regexp) map[int]string {
	out := map[int]string{}
	ms := marker.FindAllStringSubmatchIndex(user, -1)
	for i, m := range ms {
		var n int
		fmt.Sscan(user[m[2]:m[3]], &n)
		end := len(user)
		if i+1 < len(ms) {
			end = ms[i+1][0]
		}
		out[n] = user[m[1]:end]
	}
	return out
}

var (
	hashBlock  = regexp.MustCompile(`(?m)^### FUNCTION (\d+)`)
	equalBlock = regexp.MustCompile(`(?m)^=== FUNCTION (\d+) ===`)
	problemNo  = regexp.MustCompile(`(?m)^Problem (\d+) `)
)

// replayProvider answers like a model, from the recording.
func replayProvider(t *testing.T, rec recording) *provider {
	t.Helper()
	p := &provider{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.bodies = append(p.bodies, string(b))
		p.mu.Unlock()
		var req struct {
			Messages []struct{ Role, Content string }
		}
		json.Unmarshal(b, &req)
		system, user := "", ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				system = m.Content
			} else {
				user = m.Content
			}
		}
		var reply string
		switch {
		case strings.HasPrefix(system, "You check findings"):
			var items []map[string]any
			for n, blk := range blocks(user, hashBlock) {
				name := ""
				if m := defName.FindStringSubmatch(blk); m != nil {
					name = m[1]
				}
				rec := rec.Validate[name]
				for _, pm := range problemNo.FindAllStringSubmatch(blk, -1) {
					var k int
					fmt.Sscan(pm[1], &k)
					item := map[string]any{"function": n, "problem": k, "verdict": "confirmed"}
					for _, v := range rec {
						if int(v["problem"].(float64)) == k {
							for kk, vv := range v {
								item[kk] = vv
							}
							item["function"] = n
						}
					}
					items = append(items, item)
				}
			}
			out, _ := json.Marshal(items)
			reply = string(out)
		case strings.HasPrefix(system, "You fix reliability problems"):
			var sb strings.Builder
			for n, blk := range blocks(user, equalBlock) {
				m := defName.FindStringSubmatch(blk)
				if m == nil {
					continue
				}
				code, ok := rec.Draft[m[1]]
				if !ok {
					continue
				}
				fmt.Fprintf(&sb, "=== FUNCTION %d ===\n", n)
				for k := 1; k <= strings.Count(blk, "\n   Why it matters:")+1 && strings.Contains(system, "VERDICT"); k++ {
					fmt.Fprintf(&sb, "VERDICT %d: confirmed\n", k)
				}
				fmt.Fprintf(&sb, "```python\n%s\n```\n", code)
			}
			reply = sb.String()
		case strings.Contains(system, "production-reliability reviewer"):
			var items []map[string]any
			for n, blk := range blocks(user, hashBlock) {
				m := defName.FindStringSubmatch(blk)
				if m == nil {
					continue
				}
				for _, v := range rec.Review[m[1]] {
					item := map[string]any{"function": n}
					for kk, vv := range v {
						item[kk] = vv
					}
					items = append(items, item)
				}
			}
			out, _ := json.Marshal(items)
			reply = string(out)
		}
		out, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": reply}}}})
		w.Write(out)
	}))
	t.Cleanup(p.Close)
	return p
}

func TestEvalBench(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	var rec recording
	b, err := os.ReadFile(filepath.Join(root, "bench", "llm", "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	for _, f := range []string{"demo/shop/app.py", "bench/llm/fixtures/inventory.py"} {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(src, filepath.Base(f)), data, 0o644)
	}
	rulesDir, _ := filepath.Abs(filepath.Join(root, "rules"))
	data := t.TempDir()

	// Rules alone: the reference the model may never change.
	base := mustCLI(t, "scan", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--format", "json")
	type rf struct {
		ID       string
		CheckID  string `json:"check_id"`
		Title    string
		Location    struct {
			File      string
			StartLine int `json:"start_line"`
			Symbol    string
		}
		Fix   struct{ Kind, Patch string }
		Model *struct {
			Verdict        string
			AlternativeFix *struct{ Patch string } `json:"alternative_fix"`
		}
	}
	type rep struct {
		Findings []rf
		Model    *struct {
			Confirmed, Doubted, FixesDrafted, NewPatterns, Shadow, Ungrounded, Requests, Reused int
			SummaryLine                                                                       string `json:"summary_line"`
		}
	}
	var before rep
	decodeFirst(t, base, &before)
	ruleFixes := map[string]string{}
	for _, f := range before.Findings {
		ruleFixes[f.ID] = f.Fix.Kind + "|" + f.Fix.Patch
	}

	p := replayProvider(t, rec)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(cfg, []byte(fmt.Sprintf("version: 1\npath: %s\nrules: %s\ndata_dir: %s\nformat: json\nllm:\n%s  max_functions: 10\n  show_suggested: true\n",
		src, rulesDir, data, strings.Replace(llmOn(p.URL), "  max_functions: 2\n", "", 1))), 0o600)
	out := mustCLI(t, "scan", "--config", cfg)
	var after rep
	decodeFirst(t, out, &after)

	// Guarantee: every rule finding is still there with its template fix.
	got := map[string]rf{}
	for _, f := range after.Findings {
		got[f.ID] = f
	}
	for id, fix := range ruleFixes {
		f, ok := got[id]
		if !ok {
			t.Errorf("rule finding %s disappeared", id)
			continue
		}
		if strings.HasPrefix(fix, "template|") && f.Fix.Kind+"|"+f.Fix.Patch != fix {
			t.Errorf("template fix of %s changed", id)
		}
	}

	// Case 1: verdicts on template-fix findings.
	var validated, confirmed int
	for _, f := range after.Findings {
		if f.Fix.Kind == "template" && f.Model != nil && f.Model.Verdict != "" {
			validated++
			if f.Model.Verdict == "confirmed" {
				confirmed++
			}
		}
	}
	// Case 2: guidance-only rule findings that got a verified draft.
	var guidance, drafted int
	for _, f := range before.Findings {
		if f.Fix.Kind == "guidance" {
			guidance++
			if g := got[f.ID]; g.Fix.Kind == "ai-draft" {
				drafted++
			}
		}
	}
	// Case 3: planted problems found, clean functions not flagged.
	var found, falsePos int
	for _, f := range after.Findings {
		if !strings.HasPrefix(f.CheckID, "ai.") {
			continue
		}
		hit := false
		for _, pl := range rec.Planted {
			if f.Location.File == pl.File && f.Location.Symbol == pl.Function && f.CheckID == "ai."+pl.Category {
				hit = true
			}
		}
		if hit {
			found++
		} else {
			falsePos++
		}
	}
	sources := map[string]int{}
	for _, f := range after.Findings {
		sources[f.Fix.Kind]++
		if f.Model != nil && f.Model.AlternativeFix != nil {
			sources["alternative ai-draft"]++
		}
	}
	score := map[string]any{
		"fix_sources":           sources,
		"case1_confirm_rate":    ratio(confirmed, validated),
		"case2_draft_pass_rate": ratio(drafted, guidance),
		"case3_recall":          ratio(found, len(rec.Planted)),
		"case3_false_positives": falsePos,
		"requests":              p.hits(),
	}
	sc, _ := json.MarshalIndent(score, "", "  ")
	t.Logf("model-assist scorecard:\n%s\n%s", sc, after.Model.SummaryLine)
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "note: no model draft") {
			t.Log(l)
		}
	}

	// Pass bars (bench/llm/README.md).
	if validated == 0 || ratio(confirmed, validated) < 0.75 {
		t.Errorf("case 1: %d of %d confirmed; bar 75%%", confirmed, validated)
	}
	if guidance == 0 || ratio(drafted, guidance) < 0.66 {
		t.Errorf("case 2: %d of %d guidance findings got a verified draft; bar 66%%", drafted, guidance)
	}
	if found < len(rec.Planted) || falsePos > 0 {
		t.Errorf("case 3: found %d of %d planted problems with %d false positives; bar: all, none", found, len(rec.Planted), falsePos)
	}
	if after.Model.Ungrounded < 1 {
		t.Errorf("the hallucinated claim must be dropped by grounding")
	}

	// Summary numbers match what the findings show.
	var c, d int
	for _, f := range after.Findings {
		if f.Model != nil && f.Model.Verdict == "confirmed" {
			c++
		}
		if f.Model != nil && f.Model.Verdict == "doubtful" {
			d++
		}
	}
	if after.Model.Confirmed != c || after.Model.Doubted != d || after.Model.Requests != p.hits() {
		t.Errorf("summary %+v does not match the findings (%d confirmed, %d doubted, %d requests)", *after.Model, c, d, p.hits())
	}
	var dg struct {
		Runs, Confirmed, Doubted, Requests int
	}
	decodeFirst(t, mustCLI(t, "digest", "--config", cfg, "--json"), &dg)
	if dg.Runs != 1 || dg.Confirmed != after.Model.Confirmed || dg.Doubted != after.Model.Doubted || dg.Requests != after.Model.Requests {
		t.Errorf("digest %+v does not match the run summary %+v", dg, *after.Model)
	}

	// No secrets and no detection logic in any prompt.
	set, err := rules.LoadPaths(rulesDir)
	if err != nil {
		t.Fatal(err)
	}
	var conds []string
	for _, c := range set.Sorted() {
		if c.Detect != nil && len(c.Detect.Condition) > 30 {
			conds = append(conds, c.Detect.Condition)
		}
	}
	for i := 0; i < p.hits(); i++ {
		body := p.body(i)
		if strings.Contains(body, "sk-live-4f9c2b7e1d8a6f3c5b0e9d7a") {
			t.Fatalf("request %d carried a secret", i)
		}
		for _, cond := range conds {
			if strings.Contains(body, cond) {
				t.Fatalf("request %d carried detection logic: %q", i, cond)
			}
		}
	}
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}
