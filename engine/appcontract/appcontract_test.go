// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appcontract

import "testing"

func TestValidFinding(t *testing.T) {
	for _, tc := range []struct {
		command, id string
		want        bool
	}{
		{CommandFix, "f-0123456789ab", true},
		{CommandExplain, "f-0123456789ab", true},
		{CommandFix, FindingAll, true},
		{CommandExplain, FindingAll, false},
		{CommandFix, "f-0123456789AB", false}, // callers lower-case
		{CommandFix, "f-1", false},
		{CommandFix, "f-0123456789abc", false},
		{CommandFix, "f-0123456789ab; rm -rf /", false},
		{CommandFix, "", false},
	} {
		if got := ValidFinding(tc.command, tc.id); got != tc.want {
			t.Errorf("ValidFinding(%q, %q) = %v", tc.command, tc.id, got)
		}
	}
}

func TestLoginAndCommands(t *testing.T) {
	for login, want := range map[string]bool{"octocat": true, "dependabot[bot]": true, "a-b": true, "-a": false, "x\n@evil": false, "": false} {
		if Login.MatchString(login) != want {
			t.Errorf("Login %q: %v", login, !want)
		}
	}
	if !KnownCommand(CommandRescan) || KnownCommand("merge") || ListCommands() != "fix, explain or rescan" {
		t.Errorf("commands: %q", ListCommands())
	}
}
