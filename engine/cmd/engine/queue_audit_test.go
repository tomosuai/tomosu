// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestQueueMemoryAuditInTerminalAndConsole(t *testing.T) {
	e := startConsole(t, "")
	var fs struct {
		Findings []struct {
			ID string `json:"id"`
		} `json:"findings"`
	}
	waitFor(t, func() bool {
		json.Unmarshal([]byte(e.get(t, "/api/findings?view=pre-merge")), &fs)
		return len(fs.Findings) > 0
	})
	id := fs.Findings[0].ID
	if code, out := e.post(t, "/api/findings/"+id+"/reject", url.Values{"reason": {"false-positive"}}); code != 200 {
		t.Fatalf("reject: %d %v", code, out)
	}
	// A reject without a contributable reason does not enter the queue.
	rejected := 1
	if len(fs.Findings) > 1 {
		e.post(t, "/api/findings/"+fs.Findings[1].ID+"/reject", url.Values{"reason": {"other"}})
		rejected++
	}

	if page := e.get(t, "/contributions"); !strings.Contains(page, "Rejected findings → your rules (1)") || !strings.Contains(page, `name="finding" value="`+id+`"`) {
		t.Fatalf("queue on the page:\n%s", page)
	}
	out, err := cli(t, "contrib", "queue", "--engine", e.ui)
	if err != nil || !strings.Contains(out, "1 rejected finding(s)") || !strings.Contains(out, id) {
		t.Fatalf("contrib queue: %v\n%s", err, out)
	}
	out, err = cli(t, "rules", "contribute", "finding:"+id, "--engine", e.ui)
	if err != nil || !strings.Contains(out, "False positive") || !strings.Contains(out, "Nothing was sent") {
		t.Fatalf("draft: %v\n%s", err, out)
	}
	out, err = cli(t, "rules", "contribute", "finding:"+id, "--engine", e.ui, "--token", consoleToken, "--yes", "--signoff", "Ana B <ana@example.com>", "--target", "bundle")
	if err != nil || !strings.Contains(out, "saved as a bundle") {
		t.Fatalf("send: %v\n%s", err, out)
	}
	if page := e.get(t, "/contributions"); strings.Contains(page, "Rejected findings → your rules (1)") {
		t.Fatal("a contributed finding leaves the queue")
	}
	// Auto Contribute sends what was only saved as a file, once.
	if page := e.get(t, "/contributions"); !strings.Contains(page, "Auto Contribute (1)") || !strings.Contains(page, `action="/contribute/plan"`) {
		t.Fatalf("auto contribute card:\n%.800s", page)
	}
	// The console makes a plan first; nothing is sent until Apply plan.
	if resp, err := http.PostForm(e.ui+"/contribute/plan", url.Values{"token": {consoleToken}, "format": {"html"}}); err != nil {
		t.Fatal(err)
	} else {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if page := string(b); !strings.Contains(page, "Auto Contribute plan") || !strings.Contains(page, "Apply plan") || !strings.Contains(page, `action="/api/contributions/auto/`) {
			t.Fatalf("plan page:\n%.1500s", page)
		}
	}
	out, err = cli(t, "rules", "contribute", "--all", "--engine", e.ui, "--token", consoleToken, "--signoff", "Ana B <ana@example.com>")
	if err != nil || !strings.Contains(out, "Auto Contribute: 1 item") || !strings.Contains(out, "https://github.com/") || !strings.Contains(out, "/new/main?") {
		t.Fatalf("contribute --all: %v\n%s", err, out)
	}
	if page := e.get(t, "/contributions"); !strings.Contains(page, "Auto Contribute (0)") {
		t.Fatal("after Auto Contribute nothing is left to send, and the sign-off is remembered")
	}

	// Agent memory: explained, with statistics, in both.
	if page := e.get(t, "/memory"); strings.Contains(page, "What it stores, and why") || !strings.Contains(page, "kept, then deleted") {
		t.Fatalf("memory page:\n%.500s", page)
	}
	out, err = cli(t, "memory", "stats", "--data-dir", e.data)
	if err != nil || !strings.Contains(out, "What it stores, and why") {
		t.Fatalf("memory stats: %v\n%s", err, out)
	}
	if code, _ := e.post(t, "/api/memory/reset", url.Values{"confirm": {"no"}}); code != 400 {
		t.Fatalf("reset needs the confirmation: %d", code)
	}

	// Audit: page, API formats, and the CLI.
	page := e.get(t, "/audit")
	for _, want := range []string{"reliability weakness rate", "acme/svc", "Agents that ran", "Decisions and changes", "rejected"} {
		if !strings.Contains(page, want) {
			t.Errorf("audit page lacks %q", want)
		}
	}
	var rep struct {
		Summary struct {
			Files, FilesWithFindings int
			FileWeaknessRate         float64 `json:"file_weakness_rate"`
			Rejected                 int
		}
	}
	json.Unmarshal([]byte(e.get(t, "/api/audit?since=7d")), &rep)
	if rep.Summary.Rejected != rejected {
		t.Errorf("audit summary: %+v", rep.Summary)
	}
	if csv := e.get(t, "/api/audit?format=csv&table=files"); !strings.HasPrefix(csv, "repo,file,findings") {
		t.Errorf("csv: %s", csv)
	}
	out, err = cli(t, "audit", "--engine", e.ui, "--format", "text")
	if err != nil || !strings.Contains(out, "reliability weakness rate") {
		t.Fatalf("audit --engine: %v\n%s", err, out)
	}
	out, err = cli(t, "audit", e.src, "--rules", e.rules, "--data-dir", t.TempDir(), "--format", "csv")
	if err != nil || !strings.HasPrefix(out, "repo,commit") {
		t.Fatalf("audit path: %v\n%s", err, out)
	}

	// Setup health and production services from the terminal.
	if out, err := cli(t, "health", "--engine", e.ui, "--json"); err != nil || !strings.Contains(out, "checks") {
		t.Fatalf("health: %v\n%s", err, out)
	}
	if out, err := cli(t, "runtime", "--engine", e.ui); err != nil {
		t.Fatalf("runtime: %v\n%s", err, out)
	}
}
