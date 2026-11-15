package ui

import (
	"regexp"
	"testing"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// The contribution form is prefilled for whoever is signed in with GitHub:
// their name as credit, and a sign-off with their GitHub no-reply address.
func TestContributorFromGitHub(t *testing.T) {
	credit, signoff := contributorFor(ghapp.User{Login: "vgiri2015", ID: 11621219, Name: "Giri R"}, "https://github.com")
	if credit != "Giri R" || signoff != "Giri R <11621219+vgiri2015@users.noreply.github.com>" {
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
