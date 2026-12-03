// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// `dev practice-model`: a stand-in for a model provider, for trying model
// assist without an API key (docs/try-it/05-model-assist.md) and for the
// benchmark (bench/llm). It speaks the OpenAI-compatible chat API and answers
// from recorded answers keyed by request kind and function name, so the same
// code always gets the same answer. It is not a model: it knows only the
// functions in its recording.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
)

// recording is bench/llm/recorded.json.
type recording struct {
	Validate map[string][]map[string]any `json:"validate"`
	Draft    map[string]string           `json:"draft"`
	Review   map[string][]map[string]any `json:"review"`
	Planted  []struct{ File, Function, Category string }
}

var (
	defName    = regexp.MustCompile(`(?m)^\s*(?:\d+: )?(?:async\s+)?def\s+(\w+)\s*\(`)
	hashBlock  = regexp.MustCompile(`(?m)^### FUNCTION (\d+)`)
	equalBlock = regexp.MustCompile(`(?m)^=== FUNCTION (\d+) ===`)
	problemNo  = regexp.MustCompile(`(?m)^Problem (\d+) `)
)

// blocks splits a request on a block marker, by block number.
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

// practiceReply answers one request from the recording.
func practiceReply(rec recording, system, user string) string {
	switch {
	case strings.HasPrefix(system, "You check findings"):
		items := []map[string]any{}
		for n, blk := range blocks(user, hashBlock) {
			name := ""
			if m := defName.FindStringSubmatch(blk); m != nil {
				name = m[1]
			}
			for _, pm := range problemNo.FindAllStringSubmatch(blk, -1) {
				var k int
				fmt.Sscan(pm[1], &k)
				item := map[string]any{"function": n, "problem": k, "verdict": "confirmed"}
				for _, v := range rec.Validate[name] {
					if p, _ := v["problem"].(float64); int(p) == k {
						for kk, vv := range v {
							item[kk] = vv
						}
						item["function"] = n
					}
				}
				items = append(items, item)
			}
		}
		b, _ := json.Marshal(items)
		return string(b)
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
			if strings.Contains(system, "VERDICT") {
				for k := 1; k <= strings.Count(blk, "\n   Why it matters:")+1; k++ {
					fmt.Fprintf(&sb, "VERDICT %d: confirmed\n", k)
				}
			}
			fmt.Fprintf(&sb, "```python\n%s\n```\n", code)
		}
		return sb.String()
	case strings.HasPrefix(system, "You fix one reliability problem"):
		// `fix draft` and `fix accept` ask for one function at a time: answer
		// with the recorded draft of the first function the request shows.
		for _, m := range defName.FindAllStringSubmatch(user, -1) {
			if code, ok := rec.Draft[m[1]]; ok {
				return "```python\n" + code + "\n```\n"
			}
		}
		return "No recorded draft for this function."
	case strings.Contains(system, "production-reliability reviewer"):
		items := []map[string]any{}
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
		b, _ := json.Marshal(items)
		return string(b)
	}
	return "[]"
}

// practiceHandler serves the OpenAI-compatible chat API from a recording.
// seen, when set, receives every request body.
func practiceHandler(rec recording, seen func(body string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		if seen != nil {
			seen(string(b))
		}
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
		out, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": practiceReply(rec, system, user)}}}})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	})
}

func loadRecording(path string) (recording, error) {
	var rec recording
	b, err := os.ReadFile(path)
	if err != nil {
		return rec, err
	}
	return rec, json.Unmarshal(b, &rec)
}

func devPracticeModel(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("dev practice-model", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:7700", "address to listen on")
	file := fs.String("recordings", "bench/llm/recorded.json", "recorded answers")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rec, err := loadRecording(*file)
	if err != nil {
		return fmt.Errorf("recordings: %w", err)
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "practice model (recorded answers, not a real model) on http://%s\n", ln.Addr())
	return http.Serve(ln, practiceHandler(rec, nil))
}
