// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

// The model is told what production raised (with values already removed), so
// "Unrecognized pipeline stage name: <str>" can lead it to the bad stage name
// in the one function it is given.
func TestEvidenceSummaryCarriesTheErrors(t *testing.T) {
	s := &llmStage{checks: map[string]*rules.Check{}}
	r := finding.Finding{CheckID: "R16.unhandled-crash", Investigation: &finding.Investigation{
		Errors: []string{"MongoServerError: Unrecognized pipeline stage name: <str> (12 times)"},
		Clues:  []finding.Clue{{Kind: finding.ClueException, File: "lib/dao.js", Line: 10, Detail: "raised MongoServerError"}},
	}}
	got := s.evidenceSummary(r)
	if !strings.Contains(got, "Errors raised in production") || !strings.Contains(got, "Unrecognized pipeline stage name: <str>") {
		t.Errorf("summary lacks the errors:\n%s", got)
	}
	if strings.Index(got, "Errors raised in production") > strings.Index(got, "Evidence pointing at code") {
		t.Errorf("errors should come before the code clues:\n%s", got)
	}
	if !strings.Contains(got, "Priority: first name the code that produces the errors") {
		t.Errorf("the model must be told to start with the code that produces the errors:\n%s", got)
	}
	r.Investigation.Errors = nil
	if strings.Contains(s.evidenceSummary(r), "Errors raised in production") {
		t.Errorf("no errors, no errors section")
	}
}

// The agent reads the best suspect, others only when nearly as strong or when
// an exception was raised in them; the error handler that reports a failure
// must not crowd out the function it came from.
func TestWorthReading(t *testing.T) {
	handler := finding.Suspect{File: "lib/responseHandler.js", Score: 1, Why: []string{"logged error \"Unhandled error.\""}}
	origin := finding.Suspect{File: "src/orders/orderFacade.js", Symbol: "adminDashboard", Score: 0.56, Why: []string{"raised Error: Dashboard aggregation failed (17 times)"}}
	nearby := finding.Suspect{File: "lib/a.js", Score: 0.62, Why: []string{"calls something"}}
	weak := finding.Suspect{File: "lib/b.js", Score: 0.4, Why: []string{"called from checkout"}}
	if !worthReading(0, weak) {
		t.Errorf("the first suspect is always read")
	}
	if !worthReading(1, origin) || !worthReading(1, nearby) {
		t.Errorf("a raised exception, or a near-best score, should be read")
	}
	logged := finding.Suspect{File: "src/orders/orderFacade.js", Symbol: "adminDashboard", Score: 0.56, Why: []string{"logged error \"BLOCKING_LOOP: CPU-intensive computation\" (9 times)"}}
	if !worthReading(1, logged) {
		t.Errorf("a function that logs an error should be read")
	}
	warned := finding.Suspect{File: "lib/c.js", Score: 0.3, Why: []string{"logged warning \"slow\" (3 times)"}}
	if worthReading(1, warned) {
		t.Errorf("a logged warning is not enough")
	}
	if worthReading(1, weak) {
		t.Errorf("a weak suspect with no exception should be skipped")
	}
	if !worthReading(0, handler) {
		t.Errorf("the best suspect is read")
	}
}
