// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book

import (
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
)

// A new kind of error asks the agent again; the same error with another
// count does not.
func TestAgentKeyFollowsTheKindOfError(t *testing.T) {
	mk := func(errs ...string) finding.Finding {
		return finding.Finding{ID: "r-1", Investigation: &finding.Investigation{
			Suspects: []finding.Suspect{{File: "lib/dao.js", Symbol: "listOrders"}}, Errors: errs}}
	}
	a := agentKey(mk("MongoServerError: Unrecognized pipeline stage name: <str> (12 times)"))
	b := agentKey(mk("MongoServerError: Unrecognized pipeline stage name: <str> (97 times)"))
	if a != b {
		t.Errorf("the count changed the key:\n%s\n%s", a, b)
	}
	if c := agentKey(mk("TypeError: x is not a function (3 times)")); c == a {
		t.Errorf("a different error kept the key: %s", c)
	}
	d1, d2 := agentKey(mk("ECONNRESET (4 times)")), agentKey(mk("ECONNRESET (40 times)"))
	if d1 != d2 {
		t.Errorf("a message-less error's count changed the key: %s vs %s", d1, d2)
	}
	if agentKey(mk()) == a {
		t.Errorf("errors should be part of the key")
	}
}
