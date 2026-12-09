package ui

import (
	"testing"

	"github.com/tomosuai/tomosu/engine/ghapp"
)

// Security review S2: push access to one repository must not let someone
// change findings in another, and a repository missing from the person's
// list is refused, even for an admin.
func TestCanWriteRefusesRepositoriesOutsideTheList(t *testing.T) {
	admins := []string{"boss"}
	s := &server{cfg: Config{GitHub: &GitHub{Admins: func() []string { return admins }}}}
	dev := &session{user: ghapp.User{Login: "dev"}, repos: map[string]ghapp.Repo{
		"acme/a":    {FullName: "acme/a", Push: true},
		"acme/read": {FullName: "acme/read", Push: false},
	}}
	boss := &session{user: ghapp.User{Login: "boss"}, repos: map[string]ghapp.Repo{
		"acme/a": {FullName: "acme/a", Push: true},
	}}
	cases := []struct {
		se   *session
		repo string
		want bool
	}{
		{dev, "acme/a", true},
		{dev, "https://github.com/acme/a.git", true},
		{dev, "git@github.com:Acme/A.git", true},
		{dev, "acme/b", false},                              // not in the list
		{dev, "acme/read", false},                           // read only
		{dev, "https://gitlab.com/acme/a", false},           // same name, other host
		{dev, "gitlab.example.com/acme/a/sub", false},       // other host
		{dev, "my-service", false},                          // local code, not an admin
		{boss, "acme/b", false},                             // admins don't widen GitHub's answer
		{boss, "https://bitbucket.org/acme/a", false},       // other host
		{boss, "my-service", true},                          // local code, admin
		{dev, "", true},                                     // no repository: push somewhere
		{&session{user: ghapp.User{Login: "x"}}, "", false}, // no push anywhere
		{&session{key: true}, "acme/b", true},               // key-unlocked browser
	}
	for _, c := range cases {
		if got := s.canWrite(c.se, c.repo); got != c.want {
			t.Errorf("%s on %q: got %v, want %v", c.se.user.Login, c.repo, got, c.want)
		}
	}
}

// GitLab sessions keep their own list: nested groups work, and a GitHub
// address with the same path is refused.
func TestCanWriteForGitLabSessions(t *testing.T) {
	s := &server{cfg: Config{}}
	se := &session{host: "gitlab", user: ghapp.User{Login: "dev"}, repos: map[string]ghapp.Repo{
		"group/sub/api": {FullName: "group/sub/api", Push: true},
	}}
	for repo, want := range map[string]bool{
		"group/sub/api":                    true,
		"https://gitlab.com/group/sub/api": true,
		"group/sub/other":                  false,
		"https://github.com/group/sub":     false,
	} {
		if got := s.canWrite(se, repo); got != want {
			t.Errorf("%q: got %v, want %v", repo, got, want)
		}
	}
}
