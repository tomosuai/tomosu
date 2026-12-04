// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"bytes"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

// reportRuntime is a running engine that sees one service.
type reportRuntime struct{ stubRuntime }

var reportSvc = graph.ServiceSummary{ID: 7, Env: "prod", Name: "shop-api", Instances: 2, Versions: []string{"c1"},
	Requests: 1200, Errors: 50, ErrorRate: 0.042, P95Ms: 880, Endpoints: 5, LinkedEndpoints: 4,
	Code: graph.CodeStatus{Indexed: true, Repo: "demo/shop", Commit: "c1", Match: "commit"}}

func (reportRuntime) Services() ([]graph.ServiceSummary, error) {
	return []graph.ServiceSummary{reportSvc}, nil
}
func (reportRuntime) Service(id int64) (*graph.ServiceDetail, error) {
	if id != reportSvc.ID {
		return nil, sql.ErrNoRows
	}
	return &graph.ServiceDetail{Summary: reportSvc}, nil
}

// Runtime has its own address, a Report column after To fix with view and
// download links, and each service's report is a PDF.
func TestRuntimeReportPDF(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	h, err := Handler(Config{Recs: b, Runtime: reportRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	// The start page goes to Runtime.
	r, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.Request.URL.Path != "/runtime" {
		t.Fatalf("/ ends at %s, want /runtime", r.Request.URL.Path)
	}
	page := get(t, srv.URL+"/runtime")
	for _, want := range []string{"<th>To fix</th><th>Report</th>", `href="/runtime/report?service=7"`,
		`data-report="7"`, `data-report-version=`, `class="newtag"`, `href="/runtime"`} {
		if !strings.Contains(page, want) {
			i := strings.Index(page, "runtime/report")
			t.Fatalf("runtime page lacks %q: %.300s", want, page[max(i-200, 0):])
		}
	}
	if strings.Contains(page, ">Agent memory<") || !strings.Contains(page, ">Memory<") {
		t.Fatal("the menu still says Agent memory")
	}
	fetch := func(q string) *http.Response {
		r, err := http.Get(srv.URL + "/runtime/report?" + q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r = fetch("service=7")
	body, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(body, []byte("%PDF-")) {
		t.Fatalf("view: %d %s %.40q", r.StatusCode, r.Header.Get("Content-Type"), body)
	}
	if cd := r.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") || !strings.Contains(cd, "runtime-prod-shop-api-") {
		t.Fatalf("view disposition: %s", cd)
	}
	if cd := fetch("service=7&download=1").Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("download disposition: %s", cd)
	}
	for _, q := range []string{"service=8", "service=x"} {
		if r := fetch(q); r.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %d", q, r.StatusCode)
		}
	}
}

// The report marker's version changes when what is to fix changes, and
// not when the same recommendations are listed in another order.
func TestFixVersion(t *testing.T) {
	a := fixVersion([]string{"f1|runtime|guidance", "f2|pre-merge+runtime|template|change"})
	if b := fixVersion([]string{"f2|pre-merge+runtime|template|change", "f1|runtime|guidance"}); a != b {
		t.Fatal("order changes the version")
	}
	if c := fixVersion([]string{"f1|runtime|ai-draft|change", "f2|pre-merge+runtime|template|change"}); a == c {
		t.Fatal("a new fix does not change the version")
	}
}
