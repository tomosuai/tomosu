// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixspec

import "testing"

func intp(i int) *int { return &i }

func TestValidateNewActions(t *testing.T) {
	good := []Spec{
		{Steps: []Step{{Action: AddOption, Option: "signal", Values: []Value{{When: "^fetch$", Value: "AbortSignal.timeout(10000)", Arg: intp(1)}}}}},
		{Steps: []Step{{Action: InsertAfter, Statement: "defer {result}.Body.Close()", Calls: `^io\.ReadAll$`}}},
		{Steps: []Step{{Action: InsertInHandler, Statement: `console.error("{function} failed", {error})`}}},
		{Steps: []Step{{Action: AppendCall, Values: []Value{{When: "builder$", Value: ".timeout(std::time::Duration::from_secs(10))"}}}}},
		{Steps: []Step{{Action: InsertInChain, Statement: `.inspect_err(|e| eprintln!("{function}: {}", e))`, Calls: "^send$"}}},
	}
	for i, s := range good {
		if err := s.Validate(); err != nil {
			t.Errorf("good[%d]: %v", i, err)
		}
	}
	bad := []Spec{
		{Steps: []Step{{Action: AddOption, Option: "signal", Values: []Value{{When: "^fetch$", Value: "x"}}}}},           // no arg
		{Steps: []Step{{Action: AddOption, Option: "bad-name", Values: []Value{{When: ".", Value: "x", Arg: intp(1)}}}}}, // not an identifier
		{Steps: []Step{{Action: AddOption, Option: "signal", Values: []Value{{When: ".", Value: "x", Arg: intp(-1)}}}}},  // bad position
		{Steps: []Step{{Action: InsertAfter}}},                                                   // no statement
		{Steps: []Step{{Action: InsertAfter, Statement: "x\ny"}}},                                // multi-line
		{Steps: []Step{{Action: InsertInHandler, Statement: "{unknown}"}}},                       // unknown placeholder
		{Steps: []Step{{Action: AppendCall, Values: []Value{{When: ".", Value: "timeout(1)"}}}}}, // must start with '.'
		{Steps: []Step{{Action: InsertInChain, Statement: "inspect_err(f)"}}},                    // must start with '.'
		{Steps: []Step{{Action: "rewrite", Statement: "x"}}},                                     // not insert-only
	}
	for i, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("bad[%d] accepted", i)
		}
	}
}
