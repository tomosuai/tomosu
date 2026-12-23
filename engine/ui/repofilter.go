// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// One repository picker, shared by every page that lists findings. The
// Findings page and the Audit report both need "show me one repository",
// and they need to behave the same, so the markup and the rules live here
// once rather than in each page.

import (
	"html/template"
	"net/url"
	"sort"
)

// repoChoice is one option in the picker.
type repoChoice struct {
	Name string // "" is the All option
	N    int
	On   bool
}

// repoPicker is what the "repopicker" template renders.
type repoPicker struct {
	// Path is the page the picker submits to, for example "/findings".
	Path string
	// Choices are All first, then each repository, most findings first.
	Choices []repoChoice
	// Repo is the chosen repository ("" = all).
	Repo string
	// Keep are the other query values, carried through the change so a
	// severity or a view already chosen is not lost.
	Keep url.Values
	// NoRepo counts findings that belong to no repository: runtime signals
	// seen in production with no code index to tie them to. Choosing one
	// repository hides them, and the page says so rather than leaving a
	// reader wondering where they went.
	NoRepo int
	// Label names what is being counted, for example "findings".
	Label string
	// Extra is another control rendered in the same bar, so a page does
	// not grow a second row of filters beside this one.
	Extra template.HTML
	// Reset, when set, is the link that clears every filter.
	Reset string
}

// newRepoPicker builds the picker from counts per repository. byRepo's ""
// key, when present, is the count that belongs to no repository.
func newRepoPicker(path, repo, label string, byRepo map[string]int, q url.Values) repoPicker {
	p := repoPicker{Path: path, Repo: repo, Label: label, NoRepo: byRepo[""], Keep: url.Values{}}
	for k, vals := range q {
		// The repository is the control itself, and a page number from the
		// previous repository means nothing in the next one.
		switch k {
		case "repo", "part", "page", "fpage", "spage", "gpage", "apage", "done", "problem", "id", "pr", "prnote", "n", "gate":
			continue
		}
		p.Keep[k] = append([]string{}, vals...)
	}
	total := 0
	for _, n := range byRepo {
		total += n
	}
	p.Choices = append(p.Choices, repoChoice{Name: "", N: total, On: repo == ""})
	var named []repoChoice
	seen := false
	for name, n := range byRepo {
		if name == "" {
			continue
		}
		seen = seen || name == repo
		named = append(named, repoChoice{Name: name, N: n, On: name == repo})
	}
	// A repository with nothing in this view is still shown while it is the
	// one chosen, so the control always says what is being applied instead
	// of appearing to have reset itself.
	if repo != "" && !seen {
		named = append(named, repoChoice{Name: repo, N: 0, On: true})
	}
	sort.Slice(named, func(i, j int) bool {
		if named[i].N != named[j].N {
			return named[i].N > named[j].N
		}
		return named[i].Name < named[j].Name
	})
	p.Choices = append(p.Choices, named...)
	return p
}

// Chosen reports whether one repository is being shown.
func (p repoPicker) Chosen() bool { return p.Repo != "" }

// Many reports whether there is anything to choose between. With one
// repository and nothing outside it the picker is noise, so pages leave it
// out.
func (p repoPicker) Many() bool {
	return p.Chosen() || len(p.Choices) > 2 || (len(p.Choices) == 2 && p.NoRepo > 0)
}

// The bar renders when there is a repository worth choosing or another
// control to carry. The repository select itself appears only when there
// is a choice to make, so a single-repository install sees the origin
// control without a dropdown that can only say one thing.
const repoPickerHTML = `{{define "repopicker"}}{{if or .Many .Extra}}<form class="filterbar repopicker" method="get" action="{{.Path}}">
{{range $k, $vs := .Keep}}{{range $vs}}<input type="hidden" name="{{$k}}" value="{{.}}">{{end}}{{end}}
{{if .Many}}<label class="inline"><span class="muted" style="font-size:13px">Repository</span>
<select name="repo" data-autosubmit aria-label="Repository">
{{range .Choices}}<option value="{{.Name}}"{{if .On}} selected{{end}}>{{if .Name}}{{.Name}}{{else}}All repositories{{end}} ({{.N}})</option>{{end}}
</select></label>{{else}}<input type="hidden" name="repo" value="{{.Repo}}">{{end}}
{{with .Extra}}{{.}}{{end}}
{{with .Reset}}<a class="resetf" href="{{.}}" title="Clear the repository, origin, severity and found-by filters">Reset filters</a>{{end}}
<noscript><button type="submit">Show</button></noscript>
{{if and .Chosen .NoRepo}}<span class="muted">{{.NoRepo}} {{.Label}} belong to no repository (runtime signals with no code index) and are hidden while one is chosen.</span>{{end}}
</form>{{end}}{{end}}`
