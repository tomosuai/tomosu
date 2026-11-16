package ui

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

func TestScanReportPDF(t *testing.T) {
	scans := ghscan.OpenStore(t.TempDir())
	b, _, _ := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	at := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	if err := scans.Put(ghscan.Scan{Repo: "acme/shop", Branch: "feature/pay", Commit: "abc1234", At: at, By: "octo", Files: 3, Visibility: "private", Rules: "dev/test",
		Findings: []finding.Finding{{ID: "f-1", CheckID: "01.external-call-timeouts", CheckVersion: 1, Category: "01", Origin: finding.OriginPreMerge, Weight: 0.8,
			Risk: "Waits forever.", Location: finding.Location{Repo: "acme/shop", File: "app.py", StartLine: 4, Symbol: "pay", Branch: "feature/pay"},
			Fix: &finding.Fix{Kind: finding.FixGuidance, Guidance: "Add a timeout."}}}}); err != nil {
		t.Fatal(err)
	}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Branches: &testScanner{store: scans}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	page := get(t, srv.URL+"/scan")
	for _, want := range []string{"<th>Report</th>", `href="/scan/report?id=s-`, `class="rbtn"`} {
		if !strings.Contains(page, want) {
			i := strings.Index(page, "scan/report")
			t.Fatalf("scan page lacks %q: %.200s", want, page[max(i-20, 0):])
		}
	}
	fetch := func(q string) *http.Response {
		r, err := http.Get(srv.URL + "/scan/report?" + q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := fetch("repo=acme/shop&branch=feature/pay")
	body, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(body, []byte("%PDF-")) {
		t.Fatalf("view: %d %s %.20q", r.StatusCode, r.Header.Get("Content-Type"), body)
	}
	if cd := r.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") || !strings.Contains(cd, "premerge-acme-shop-feature-pay-2026-11-15.pdf") {
		t.Fatalf("view disposition: %s", cd)
	}
	if cd := fetch("repo=ACME/shop&branch=feature/pay&download=1").Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("download disposition: %s", cd)
	}
	if r := fetch("repo=acme/shop&branch=nope"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown branch: %d", r.StatusCode)
	}
}

func TestReportFileName(t *testing.T) {
	got := ReportFileName("acme/shop", "feature/a b\"c", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if strings.ContainsAny(got, "/ \"") || !strings.HasSuffix(got, "-2026-01-02.pdf") {
		t.Fatalf("file name: %s", got)
	}
}

// Every scan of a branch is a row of its own; the newest holds the findings,
// an earlier row links to its report, and removing one removes only it.
func TestScanHistoryRows(t *testing.T) {
	scans := ghscan.OpenStore(t.TempDir())
	b, _, _ := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	t0 := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := scans.Put(ghscan.Scan{Repo: "acme/shop", Branch: "main", At: t0.Add(time.Duration(i) * time.Hour), Files: i + 1}); err != nil {
			t.Fatal(err)
		}
	}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Branches: &testScanner{store: scans}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	page := get(t, srv.URL+"/scan")
	if n := strings.Count(page, `class="rbtn"`); n != 3 {
		t.Fatalf("three scans, three rows; got %d", n)
	}
	if n := strings.Count(page, ">earlier scan<"); n != 2 {
		t.Fatalf("two rows are earlier scans; got %d", n)
	}
	id := scans.List()[2].ID
	r, err := http.Get(srv.URL + "/scan/report?id=" + id)
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != 200 {
		t.Fatalf("an earlier scan has its own report: %d", r.StatusCode)
	}
}
