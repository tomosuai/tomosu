// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/scanreport"
)

// runtimeWindow is how far back the Runtime page and its reports look.
const runtimeWindow = "the last 15 minutes"

// runtimeReport serves one service's runtime report as a PDF: what
// production shows on it and what to fix in its code (the service's To fix),
// inline to view or as a download with ?download=1. Evidence is redacted and
// Pro detection logic is never included.
func (s *server) runtimeReport(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil || s.cfg.Recs == nil {
		http.Error(w, "runtime reports need the running engine with recommendations on", http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	id, err := strconv.ParseInt(q.Get("service"), 10, 64)
	if err != nil {
		http.Error(w, "No such service. Open Runtime and pick one.", http.StatusNotFound)
		return
	}
	d, err := s.cfg.Runtime.Service(id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && d == nil) {
		http.Error(w, "No such service. Open Runtime and pick one.", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "The report could not be made: "+err.Error(), http.StatusInternalServerError)
		return
	}
	now := time.Now()
	var buf bytes.Buffer
	if err := scanreport.Write(&buf, s.runtimeReportInput(r, d.Summary, now)); err != nil {
		http.Error(w, "The report could not be made: "+err.Error(), http.StatusInternalServerError)
		return
	}
	disp := "inline"
	if q.Get("download") == "1" {
		disp = "attachment"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", disp+`; filename="`+RuntimeReportFileName(d.Summary.ServiceKeyString(), now)+`"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

// runtimeReportInput gathers what a service's runtime report says: the
// service as production shows it, and every open recommendation carrying
// its production evidence.
func (s *server) runtimeReportInput(r *http.Request, sv graph.ServiceSummary, now time.Time) scanreport.Input {
	items := s.serviceItems(r, sv.ServiceKeyString())
	fs := make([]finding.Finding, 0, len(items))
	agent := 0
	for _, it := range items {
		fs = append(fs, it.Finding)
		if it.AISuggested() || (it.Fix != nil && it.Fix.Kind == finding.FixAIDraft) {
			agent++
		}
	}
	index := sv.Code.Reason
	if sv.Code.Indexed {
		index = sv.Code.Repo + "@" + short7(sv.Code.Commit)
		if sv.Code.Match != "" {
			index += " (" + sv.Code.Match + ")"
		}
	}
	in := scanreport.Input{
		Product: brand.DisplayName, Agent: finding.Agent(),
		Repo: sv.Code.Repo, Commit: sv.Code.Commit, At: now, Generated: now,
		Rules: s.cfg.Runtime.Status().RulesVersion, Findings: fs,
		Categories: s.categoryNames(), Detectors: s.reportDetectors(fs),
		Runtime: &scanreport.Runtime{
			Service: sv.ServiceKeyString(), Window: runtimeWindow,
			Versions: sv.Versions, Instances: sv.Instances,
			Requests: sv.Requests, ErrorRate: sv.ErrorRate, P95Ms: sv.P95Ms,
			Endpoints: sv.Endpoints, Linked: sv.LinkedEndpoints, Index: index,
		},
	}
	if agent > 0 {
		in.Model = fmt.Sprintf("drafted fixes or named causes for %d of these", agent)
	}
	return in
}

func short7(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}

// RuntimeReportFileName is a runtime report's file name: product, service
// and date, with nothing a file system or header would trip on.
func RuntimeReportFileName(service string, at time.Time) string {
	n := brand.BinaryName + "-runtime-" + strings.ReplaceAll(service, " / ", "-")
	n = strings.Trim(unsafeName.ReplaceAllString(n, "-"), "-")
	if len(n) > 120 {
		n = n[:120]
	}
	return n + "-" + at.UTC().Format("2006-01-02") + ".pdf"
}
