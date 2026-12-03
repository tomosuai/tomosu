// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"regexp"
	"testing"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// The contribution form is prefilled for whoever is signed in with GitHub:
// their name as credit, and a sign-off with their GitHub no-reply address.
func TestContributorFromGitHub(t *testing.T) {
	credit, signoff := contributorFor(ghapp.User{Login: "ada-example", ID: 1000001, Name: "Ada Example"}, "https://github.com")
	if credit != "Ada Example" || signoff != "Ada Example <1000001+ada-example@users.noreply.github.com>" {
		t.Fatalf("got %q / %q", credit, signoff)
	}
	// The same shape the engine requires of a sign-off.
	if !regexp.MustCompile(`^[^<>]+ <[^<>@\s]+@[^<>\s]+>$`).MatchString(signoff) {
		t.Fatalf("the sign-off must pass the form's check: %q", signoff)
	}
	if c, s := contributorFor(ghapp.User{Login: "octo"}, "https://git.acme.example"); c != "octo" || s != "octo <octo@users.noreply.git.acme.example>" {
		t.Fatalf("no name, Enterprise host: %q / %q", c, s)
	}
	if c, s := contributorFor(ghapp.User{}, "https://github.com"); c != "" || s != "" {
		t.Fatal("nobody signed in: nothing prefilled")
	}
}
