// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package premerge

import (
	"bufio"
	"bytes"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// Changes maps a slash-separated file path to its changed line ranges.
// A file present with no ranges is entirely new.
type Changes map[string][][2]int

// HasFile reports whether a file changed at all.
func (c Changes) HasFile(p string) bool { _, ok := c[p]; return ok }

// Touches reports whether span overlaps a changed range in file p.
func (c Changes) Touches(p string, span [2]int) bool {
	rs, ok := c[p]
	if !ok {
		return false
	}
	if rs == nil {
		return true
	}
	for _, r := range rs {
		if span[0] <= r[1] && span[1] >= r[0] {
			return true
		}
	}
	return false
}

// Files lists changed files.
func (c Changes) Files() []string {
	out := make([]string, 0, len(c))
	for f := range c {
		out = append(out, f)
	}
	return out
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// GitChanges returns the lines changed in the working tree of repo relative to
// the merge base of ref and HEAD (what a pull request would add), including
// uncommitted and untracked files.
func GitChanges(repo, ref string) (Changes, error) {
	base, err := git(repo, "merge-base", ref, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("finding the merge base with %s: %w", ref, err)
	}
	out, err := git(repo, "diff", "--no-color", "--no-ext-diff", "--unified=0", "--diff-filter=AMR", "--relative", strings.TrimSpace(base))
	if err != nil {
		return nil, err
	}
	ch := ParseUnifiedDiff(out)
	untracked, err := git(repo, "ls-files", "--others", "--exclude-standard")
	if err == nil {
		for _, f := range strings.Split(strings.TrimSpace(untracked), "\n") {
			if f != "" {
				ch[f] = nil
			}
		}
	}
	return ch, nil
}

// ParseUnifiedDiff reads `git diff --unified=0` output.
func ParseUnifiedDiff(diff string) Changes {
	ch := Changes{}
	cur := ""
	newFile := false
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		l := sc.Text()
		switch {
		case strings.HasPrefix(l, "diff --git "):
			cur, newFile = "", false
		case strings.HasPrefix(l, "new file mode"):
			newFile = true
		case strings.HasPrefix(l, "+++ "):
			p := strings.TrimPrefix(l, "+++ ")
			if p == "/dev/null" {
				cur = ""
				continue
			}
			cur = strings.TrimPrefix(p, "b/")
			if newFile {
				ch[cur] = nil
			} else if _, ok := ch[cur]; !ok {
				ch[cur] = [][2]int{}
			}
		case strings.HasPrefix(l, "@@") && cur != "" && !newFile:
			m := hunkRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			start, _ := strconv.Atoi(m[1])
			n := 1
			if m[2] != "" {
				n, _ = strconv.Atoi(m[2])
			}
			if n == 0 {
				continue // pure deletion
			}
			ch[cur] = append(ch[cur], [2]int{start, start + n - 1})
		}
	}
	return ch
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// GitInfo returns the repository's origin URL (credentials stripped) and HEAD
// commit, or empty strings outside a repository.
func GitInfo(dir string) (repo, commit string) {
	if c, err := git(dir, "rev-parse", "HEAD"); err == nil {
		commit = strings.TrimSpace(c)
	}
	if u, err := git(dir, "config", "--get", "remote.origin.url"); err == nil {
		repo = stripCredentials(strings.TrimSpace(u))
	}
	return repo, commit
}

func stripCredentials(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		rest := u[i+3:]
		if at := strings.Index(rest, "@"); at >= 0 && at < strings.IndexAny(rest+"/", "/") {
			return u[:i+3] + rest[at+1:]
		}
	}
	return u
}
