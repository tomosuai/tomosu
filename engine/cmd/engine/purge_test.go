// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/events"
)

func seedPurgeData(t *testing.T, data string) {
	t.Helper()
	now := time.Now()
	if err := agentmem.Open(data, 0).Append(
		agentmem.Entry{Kind: agentmem.KindFinding, FindingID: "old", At: now.AddDate(0, 0, -10)},
		agentmem.Entry{Kind: agentmem.KindFinding, FindingID: "new", At: now},
	); err != nil {
		t.Fatal(err)
	}
	st, err := events.Open(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Add(events.Event{At: now.AddDate(0, 0, -10), Kind: events.KindScan}, events.Event{At: now, Kind: events.KindScan}); err != nil {
		t.Fatal(err)
	}
}

func TestPurgeCommandCountsFirstAndDeletesWithYes(t *testing.T) {
	data := t.TempDir()
	seedPurgeData(t, data)
	if _, err := cli(t, "purge", "--data-dir", data); err == nil {
		t.Fatal("purge needs to be told what to delete")
	}
	if _, err := cli(t, "purge", "--memory", "--service", "shop", "--data-dir", data); err == nil {
		t.Fatal("--service applies only to --runtime")
	}
	out, err := cli(t, "purge", "--memory", "--events", "--before", "7d", "--data-dir", data)
	if err != nil || !strings.Contains(out, "WOULD DELETE") || !strings.Contains(out, "Nothing was deleted") {
		t.Fatalf("without --yes it only counts: %v\n%s", err, out)
	}
	if es, _ := agentmem.Open(data, 0).Load(); len(es) != 2 {
		t.Fatalf("a count deletes nothing: %d entries", len(es))
	}
	out, err = cli(t, "purge", "--memory", "--events", "--before", "7d", "--yes", "--data-dir", data)
	if err != nil || !strings.Contains(out, "DELETED") {
		t.Fatalf("--yes deletes: %v\n%s", err, out)
	}
	es, _ := agentmem.Open(data, 0).Load()
	if len(es) != 1 || es[0].FindingID != "new" {
		t.Fatalf("only memory older than 7 days is deleted: %+v", es)
	}
	st, _ := events.Open(data, 0)
	defer st.Close()
	evs, _ := st.Query(events.Filter{})
	logged := false
	for _, e := range evs {
		logged = logged || (e.Kind == events.KindSetting && e.Label == "data purged" && e.Source == "purge")
	}
	if !logged {
		t.Fatalf("the purge is recorded in the operations log: %+v", evs)
	}
	out, err = cli(t, "purge", "--runtime", "--all", "--yes", "--json", "--data-dir", data)
	if err != nil || !strings.Contains(out, `"deleted":true`) {
		t.Fatalf("--all with no runtime data yet still works: %v\n%s", err, out)
	}
}

func TestConsolePurgeCountsThenNeedsTheWordDelete(t *testing.T) {
	e := startConsole(t, "")
	seedPurgeData(t, e.data)
	if page := e.get(t, "/indexes"); !strings.Contains(page, "Delete stored data") {
		t.Fatal("Indexes & storage offers deleting stored data")
	}
	if code, _ := e.post(t, "/api/purge", url.Values{}); code != 400 {
		t.Fatalf("nothing chosen: %d", code)
	}
	code, out := e.post(t, "/api/purge", url.Values{"memory": {"1"}, "older": {"7d"}, "action": {"count"}})
	if code != 200 || out["deleted"] != false || out["rows"].(float64) != 1 {
		t.Fatalf("Count shows the numbers only: %d %v", code, out)
	}
	if code, _ := e.post(t, "/api/purge", url.Values{"memory": {"1"}, "action": {"delete"}, "confirm": {"yes"}}); code != 400 {
		t.Fatalf("Delete needs the word delete: %d", code)
	}
	if es, _ := agentmem.Open(e.data, 0).Load(); len(es) != 2 {
		t.Fatalf("nothing deleted yet: %d", len(es))
	}
	code, out = e.post(t, "/api/purge", url.Values{"memory": {"1"}, "action": {"delete"}, "confirm": {"delete"}})
	if code != 200 || out["deleted"] != true {
		t.Fatalf("delete: %d %v", code, out)
	}
	if es, _ := agentmem.Open(e.data, 0).Load(); len(es) != 0 {
		t.Fatalf("memory deleted: %d left", len(es))
	}
	if code, _ := e.post(t, "/api/purge", url.Values{"memory": {"1"}, "action": {"count"}, "token": {"wrong-token"}}); code != 401 {
		t.Fatalf("admins only: %d", code)
	}
}
