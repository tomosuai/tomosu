// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Recommendations: the joined list of pre-merge and runtime findings, the
// reasoning trail behind each, and Accept / Reject. Viewing needs nothing; Accept and Reject need the UI token.

import (
	"context"
	"fmt"
	"github.com/tomosuai/tomosu/engine/finding"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/autofix"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/explain"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Recs supplies recommendations (the engine's book).
type Recs interface {
	List(ctx context.Context, f book.Filter) ([]book.Item, error)
	Get(ctx context.Context, id string) (*book.Item, error)
	React(ctx context.Context, id, reaction, reason, note, source string) (*book.Item, error)
	Count(ctx context.Context) (book.Counts, error)
	Checks() map[string]*rules.Check
}

var views = []struct{ Key, Label string }{
	{"open", "All open"}, {"accepted", "Accepted"}, {"rejected", "Rejected"}, {"resolved", "Resolved signals"},
}

// origins are the origin filter's options, applied on top of the view. They
// were three of the view tabs, which mixed "what state is it in" with
// "where did it come from"; they are one control now, beside the
// repository, and the old links still work.
var origins = []struct{ Key, Label string }{
	{"", "Any origin"},
	{"seen", "Pre-merge + Runtime"},
	{"runtime", "Runtime"},
	{"pre-merge", "Pre-merge review"},
}

// originOf maps a filter key to the origin it selects.
var originOf = map[string]finding.Origin{
	"seen": finding.OriginBoth, "runtime": finding.OriginRuntime, "pre-merge": finding.OriginPreMerge,
}

// findingsPerPage is how many rule cards the Code page shows at a time;
// each card lists every place its rule matched.
const findingsPerPage = 15

func (s *server) recsPage(w http.ResponseWriter, r *http.Request) {
	s.refreshForgePRs(r)
	q := r.URL.Query()
	view := firstOr(q.Get("view"), "open")
	origin := q.Get("origin")
	// The three origins used to be views. A link made before they moved
	// still means the same thing, so it is read as the origin it names.
	if _, ok := originOf[view]; ok {
		view, origin = "open", view
	}
	sev := q.Get("sev")
	repo, branch := q.Get("repo"), q.Get("branch")
	ctx := r.Context()
	if repo != "" {
		s.reachRepo(r, repo)
	}
	inView, err := s.cfg.Recs.List(ctx, book.Filter{View: view})
	// Counted before the origin narrows it, so each option says how many
	// it would show.
	byOrigin := map[string]int{}
	for _, it := range inView {
		for k, o := range originOf {
			if it.Origin == o {
				byOrigin[k]++
			}
		}
	}
	if o, ok := originOf[origin]; ok {
		var kept []book.Item
		for _, it := range inView {
			if it.Origin == o {
				kept = append(kept, it)
			}
		}
		inView = kept
	}
	// The repository picker counts everything in this view, before the
	// pickers narrow it, so each option says how many it would show. A
	// finding with no repository is counted under "" (runtime signals with
	// no code index), which the picker explains.
	byRepo := map[string]int{}
	for _, it := range inView {
		byRepo[it.Location.Repo]++
	}
	all := inView
	if repo != "" || branch != "" {
		var kept []book.Item
		for _, it := range all {
			if (repo == "" || it.Location.Repo == repo) && (branch == "" || it.Location.Branch == branch) {
				kept = append(kept, it)
			}
		}
		all = kept
	}
	counts, _ := s.cfg.Recs.Count(ctx)
	how := q.Get("how")
	lang, cat := q.Get("lang"), q.Get("cat")
	var arch *architecture
	if view == "open" {
		arch = buildArchitecture(s.archScan(ctx, repo, branch), all, s.categoryNames(), q)
	}
	part := q.Get("part")
	bySev, byRoute := map[string]int{}, map[string]int{}
	var items []book.Item
	for _, it := range all {
		bySev[strings.ToLower(it.Severity)]++
		byRoute[finding.RouteOf(it.Finding).Key]++
		if sev != "" && !strings.EqualFold(it.Severity, sev) {
			continue
		}
		if how != "" && finding.RouteOf(it.Finding).Key != how {
			continue
		}
		if !keepGlance(it, lang, cat) || !arch.keep(it, part) {
			continue
		}
		items = append(items, it)
	}
	// The at-a-glance row describes everything in the repository and view
	// chosen, before severity, language or category narrow the list, so
	// each part still says how much it holds; the parts chosen are marked.
	glanceRow := buildGlance(all, s.categoryNames(), q, lang, cat)
	routes := routeCounts(byRoute)
	// Most urgent first; the book's own order (seen in production, weight)
	// is kept within each severity.
	sort.SliceStable(items, func(i, j int) bool {
		return finding.SeverityRank(items[i].Severity) < finding.SeverityRank(items[j].Severity)
	})
	cards := ruleCards(items, s.app() != nil, graph.RejectReasons, s.prsByFinding(), s.categoryNames())
	withConfidence(cards, s.histories(ctx))
	// Scoped to the repository being looked at, so the bar answers "what
	// about this one?" rather than always naming another.
	pending := s.repoState(r, repo)
	picker := newRepoPicker("/findings", repo, "findings", byRepo, q)
	picker.Extra = originSelect(origin, byOrigin, len(inView)) + sevSelect(sev, bySev, len(all)) + howSelect(how, routes, len(all))
	for _, k := range []string{"origin", "sev", "how"} {
		picker.Keep.Del(k) // the controls, not their cargo
	}
	// Reset filters: back to this tab with nothing narrowing it.
	if repo != "" || branch != "" || origin != "" || sev != "" || how != "" || lang != "" || cat != "" || part != "" {
		picker.Reset = "/findings?view=" + url.QueryEscape(view)
	}
	pg := paginate(q, "page", len(cards), findingsPerPage)
	// The PRI card names the repository being looked at. A branch alone
	// (a link from Scanned branches) still belongs to one repository.
	priRepo := repo
	if priRepo == "" && branch != "" {
		for _, it := range all {
			if priRepo != "" && it.Location.Repo != priRepo {
				priRepo = "" // the branch name is shared by several repositories
				break
			}
			priRepo = it.Location.Repo
		}
	}
	data := map[string]any{"PRI": s.priView(), "PRIRepo": priRepo, "PRIBack": findingsBack(q), "Product": brand.DisplayName, "Cards": pageOf(cards, pg), "Pager": pg, "Matching": len(items), "View": view, "Views": views, "Counts": counts,
		"Sev": sev, "BySev": bySev, "Routes": routes, "How": how, "HowName": finding.RouteName[how],
		"RepoPicker": picker, "Pending": pending,
		"Origin": origin, "Origins": origins, "ByOrigin": byOrigin, "Repo": repo, "Branch": branch, "Scanned": q.Get("n"), "SkippedN": q.Get("skipped"), "All": len(all), "GitHubOn": s.app() != nil, "Reasons": graph.RejectReasons,
		"Checks": s.cfg.Recs.Checks(), "Error": errString(err), "Done": q.Get("done"), "DoneID": q.Get("id"),
		"Problem": q.Get("problem"), "PR": safeURL(q.Get("pr")), "PRNote": q.Get("prnote"), "Gate": s.gates.get(q.Get("gate")),
		"NA": q.Get("na"), "NR": q.Get("nr"), "Glance": glanceRow, "Architecture": arch}
	// Both bulk buttons are live by default; the one that undoes what was
	// just done is grayed out after Accept all or Reject all.
	data["NoReject"] = q.Get("done") == "bulk-accepted"
	data["NoAccept"] = q.Get("done") == "bulk-rejected"
	// Also right after a branch scan, when the person lands here with
	// the branch's findings.
	if view == "open" {
		data["ProTeaser"] = s.proTeaser(repo, all)
	}
	if len(cards) == 0 {
		data["OutOfReach"] = s.outOfReach(ctx, repo)
	}
	if s.cfg.Runtime != nil {
		data["Status"] = s.cfg.Runtime.Status()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "recs", data)
}

// originSelect is the origin control that sits beside the repository one.
// Origin and repository are the two questions people ask together ("what is
// production telling me about this repository?"), so they share a bar
// rather than growing a second row of filters.
// sevSelect and howSelect are the severity and "how it was found"
// controls, in the same bar as repository and origin.
func sevSelect(chosen string, by map[string]int, all int) template.HTML {
	opts := []struct{ Key, Label string }{{"", "Any severity"}, {"critical", "Critical"}, {"high", "High"}, {"low", "Low"}}
	var b strings.Builder
	b.WriteString(`<label class="inline"><span class="muted" style="font-size:13px">Severity</span><select name="sev" data-autosubmit aria-label="Severity">`)
	for _, o := range opts {
		n := all
		if o.Key != "" {
			n = by[o.Key]
		}
		sel := ""
		if strings.EqualFold(o.Key, chosen) {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%d)</option>`, o.Key, sel, o.Label, n)
	}
	b.WriteString(`</select></label>`)
	return template.HTML(b.String())
}

func howSelect(chosen string, routes []routeCount, all int) template.HTML {
	var b strings.Builder
	b.WriteString(`<label class="inline"><span class="muted" style="font-size:13px">Group</span><select name="how" data-autosubmit aria-label="Group">`)
	fmt.Fprintf(&b, `<option value=""%s>Anything (%d)</option>`, map[bool]string{true: " selected"}[chosen == ""], all)
	for _, r := range routes {
		sel := ""
		if r.Key == chosen {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%d)</option>`, template.HTMLEscapeString(r.Key), sel, template.HTMLEscapeString(r.Name), r.N)
	}
	b.WriteString(`</select></label>`)
	return template.HTML(b.String())
}

func originSelect(chosen string, by map[string]int, all int) template.HTML {
	var b strings.Builder
	b.WriteString(`<label class="inline"><span class="muted" style="font-size:13px">Origin</span><select name="origin" data-autosubmit aria-label="Origin">`)
	for _, o := range origins {
		n := all
		if o.Key != "" {
			n = by[o.Key]
		}
		sel := ""
		if o.Key == chosen {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%d)</option>`, template.HTMLEscapeString(o.Key), sel, template.HTMLEscapeString(o.Label), n)
	}
	b.WriteString(`</select></label>`)
	return template.HTML(b.String())
}

// routeCount is one route and how many findings took it.
type routeCount struct {
	Key, Name string
	N         int
}

// routeCounts puts counts in the fixed route order, leaving out routes
// nothing took, so a bar of them does not jump about between scans.
func routeCounts(by map[string]int) []routeCount {
	var out []routeCount
	for _, k := range finding.RouteOrder {
		if n := by[k]; n > 0 {
			out = append(out, routeCount{Key: k, Name: finding.RouteName[k], N: n})
		}
	}
	return out
}

// recRow is one finding plus the page context its row needs, so the row
// markup can be written once and used both at the top level and inside a
// group.
type recRow struct {
	book.Item
	GitHubOn bool
	Reasons  []string
}

// recGroup is the findings of one check in one file. A check that matches
// every call in a file (an API helper module, say) otherwise fills the list
// with rows that differ only in their line number.
type recGroup struct {
	Lead recRow
	More []recRow
	File string
	Name string
}

// groupMin is how many findings of one check in one file it takes before
// they are collapsed. Two rows are easier to read than a disclosure.
const groupMin = 3

// groupRecs collapses runs of the same check in the same file, keeping the
// order it was given. Nothing is dropped: the rest sit behind a disclosure.
func groupRecs(items []book.Item, githubOn bool, reasons []string) []recGroup {
	row := func(it book.Item) recRow { return recRow{Item: it, GitHubOn: githubOn, Reasons: reasons} }
	byKey := map[string]int{}
	var out []recGroup
	for _, it := range items {
		key := it.CheckID + "\x00" + it.Location.Repo + "\x00" + it.Location.File
		if it.Location.File == "" {
			out = append(out, recGroup{Lead: row(it)})
			continue
		}
		if i, ok := byKey[key]; ok {
			out[i].More = append(out[i].More, row(it))
			continue
		}
		byKey[key] = len(out)
		out = append(out, recGroup{Lead: row(it), File: it.Location.File, Name: it.Name})
	}
	// A pair stays as two rows; only a real run is worth collapsing.
	var flat []recGroup
	for _, g := range out {
		if len(g.More) > 0 && len(g.More)+1 < groupMin {
			flat = append(flat, recGroup{Lead: g.Lead, File: g.File, Name: g.Name})
			for _, m := range g.More {
				flat = append(flat, recGroup{Lead: m, File: g.File, Name: g.Name})
			}
			continue
		}
		flat = append(flat, g)
	}
	return flat
}

func (s *server) recPage(w http.ResponseWriter, r *http.Request) {
	it, err := s.cfg.Recs.Get(r.Context(), r.PathValue("id"))
	if err == nil && it == nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	data := map[string]any{"Product": brand.DisplayName, "Item": it, "Error": errString(err), "Reasons": graph.RejectReasons,
		"Done": q.Get("done"), "Problem": q.Get("problem"), "Binary": brand.BinaryName, "GitHubOn": s.app() != nil,
		"PRURL": safeURL(q.Get("pr")), "PRNote": q.Get("prnote"), "Reverted": safeURL(q.Get("reverted")), "Gate": s.gates.get(q.Get("gate"))}
	if s.cfg.FixPRs != nil && it != nil {
		data["FixPR"] = s.cfg.FixPRs.ForFinding(it.ID)
	}
	if it != nil {
		if sv := s.safety(it.ID); sv != nil {
			data["Safety"] = sv
		}
		if cv := s.connects(it.ID); cv != nil {
			data["Connects"] = cv
		}
	}
	if it != nil {
		c := s.cfg.Recs.Checks()[it.CheckID]
		trail := explain.Trail(it.Finding, c)
		data["Trail"] = trail
		data["Check"] = c
		h := s.histories(r.Context())[it.CheckID]
		conf := autofix.Score(it.Finding, h)
		data["Why"] = whyCards(it, trail, conf, h)
		if it.Reaction == nil {
			data["Conf"] = &conf
		}
		data["Elsewhere"] = s.seenElsewhere(r.Context(), it)
	}
	data["CanAsk"], data["Asked"] = s.canAsk(it), q.Get("asked")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "rec", data)
}

// seenElsewhere lists the other repositories and services where the same
// check flags code now, for the "Seen elsewhere" banner.
func (s *server) seenElsewhere(ctx context.Context, it *book.Item) []string {
	items, err := s.cfg.Recs.List(ctx, book.Filter{View: "open"})
	if err != nil {
		return nil
	}
	here := map[string]bool{it.Location.Repo: true}
	for _, e := range it.Evidence {
		here[e.Service] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, o := range items {
		if o.ID == it.ID || o.CheckID != it.CheckID {
			continue
		}
		names := []string{o.Location.Repo}
		for _, e := range o.Evidence {
			names = append(names, e.Service)
		}
		for _, n := range names {
			if n != "" && !here[n] && !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

func (s *server) apiRecs(w http.ResponseWriter, r *http.Request) {
	items, err := s.cfg.Recs.List(r.Context(), book.Filter{View: firstOr(r.URL.Query().Get("view"), "open")})
	if err != nil && items == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	out := map[string]any{"findings": items}
	if err != nil {
		out["warning"] = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) apiRec(w http.ResponseWriter, r *http.Request) {
	it, err := s.cfg.Recs.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if it == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such finding"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"finding": it, "reasoning": explain.Trail(it.Finding, s.cfg.Recs.Checks()[it.CheckID])})
}

func (s *server) apiPatch(w http.ResponseWriter, r *http.Request) {
	it, err := s.cfg.Recs.Get(r.Context(), r.PathValue("id"))
	if err != nil || it == nil || !it.Fix.DropIn() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/x-diff; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+it.ID+`.patch"`)
	_, _ = w.Write([]byte(it.Fix.Patch))
}

// react handles POST /api/findings/{id}/accept and /reject.
func (s *server) react(reaction string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		html := wantsHTML(r)
		fail := func(code int, msg string) {
			if html {
				dest, sep := "/findings/"+url.PathEscape(id), "?"
				if b := safeBack(r.FormValue("back")); b != "" {
					dest = b
					if strings.Contains(b, "?") {
						sep = "&"
					}
				}
				http.Redirect(w, r, dest+sep+"problem="+url.QueryEscape(msg), http.StatusSeeOther)
				return
			}
			writeJSON(w, code, map[string]string{"error": msg})
		}
		repo := ""
		if it, err := s.cfg.Recs.Get(r.Context(), id); err == nil && it != nil {
			repo = it.Location.Repo
		}
		actor, msg, ok := s.allow(r, scopeWrite, repo)
		if !ok {
			fail(http.StatusUnauthorized, msg)
			return
		}
		reason := r.FormValue("reason")
		if reaction == graph.ReactionAccepted {
			reason = ""
		}
		if !graph.ValidReason(reason) {
			fail(http.StatusBadRequest, "unknown reason; use one of "+strings.Join(graph.RejectReasons, ", "))
			return
		}
		note := r.FormValue("note")
		if len(note) > 500 {
			note = note[:500]
		}
		source := "api"
		switch {
		case html:
			source = "ui"
		case r.FormValue("source") == "cli":
			source = "cli"
		}
		if actor != "machine key" {
			source += ":" + actor
		}
		// Accept with GitHub connected and the person signed in: open the
		// fix pull request as them first. If it cannot be opened, say why
		// and record nothing, so they can try again.
		// failPR says why no pull request was opened. When the CI/CD check held
		// it back, the person gets its banner (issues, corrected fix, button)
		// like Accept all, not a line of text.
		failPR := func(prefix string, err error) {
			gb := gateOf(err)
			if gb == nil {
				fail(http.StatusConflict, prefix+err.Error())
				return
			}
			gate := s.gates.put(gb)
			s.event("ci/cd check", actor, "held back the pull request for "+id+": "+gb.Error())
			if !html {
				writeJSON(w, http.StatusConflict, map[string]any{"error": gb.Error(), "gate": gb})
				return
			}
			dest, sep := "/findings/"+url.PathEscape(id), "?"
			if b := safeBack(r.FormValue("back")); b != "" {
				dest = b
				if strings.Contains(b, "?") {
					sep = "&"
				}
			}
			http.Redirect(w, r, dest+sep+"gate="+url.QueryEscape(gate), http.StatusSeeOther)
		}
		var pr *fixpr.Record
		if reaction == graph.ReactionAccepted && s.cfg.FixPRs != nil {
			cur, _ := s.cfg.Recs.Get(r.Context(), id)
			switch {
			case cur == nil:
			case reportedPR(r, cur, actor) != nil:
				pr = reportedPR(r, cur, actor)
				if err := s.cfg.FixPRs.Record(*pr); err != nil {
					fail(http.StatusInternalServerError, err.Error())
					return
				}
			case r.FormValue("pr") != "0" && cur.Fix.HasChange() && s.forgeFor(r, cur) != nil:
				fse := s.forgeFor(r, cur)
				tok, err := s.forgeToken(r.Context(), r, fse)
				if err != nil {
					fail(http.StatusUnauthorized, "sign in with "+forge.Title(fse.host)+" again: "+err.Error())
					return
				}
				opened, err := s.cfg.FixPRs.OpenOn(r.Context(), cur, forge.Bound{C: forge.New(s.forgeApp(fse.host)), Tok: tok}, fse.user.Login, baseURL(r)+"/findings/"+url.PathEscape(id))
				if err != nil {
					failPR("no "+forge.RequestWord(fse.host)+" was opened: ", err)
					return
				}
				pr = opened
			case r.FormValue("pr") != "0" && cur.Fix.HasChange() && s.githubSession(r) != nil && cur.Location.Host == "":
				tok, user, err := s.GitHubToken(r.Context(), r)
				if err != nil {
					fail(http.StatusUnauthorized, "sign in with GitHub again: "+err.Error())
					return
				}
				opened, err := s.cfg.FixPRs.Open(r.Context(), cur, tok, user.Login, baseURL(r)+"/findings/"+url.PathEscape(id))
				if err != nil {
					failPR("no pull request was opened: ", err)
					return
				}
				pr = opened
			}
			if pr != nil {
				note = strings.TrimSpace(note + " pull request " + pr.URL)
			}
		}
		it, err := s.cfg.Recs.React(r.Context(), id, reaction, reason, note, source)
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		if html {
			q := url.Values{"done": {reaction}}
			if pr != nil {
				q.Set("pr", pr.URL)
				q.Set("prnote", pr.Note)
			}
			dest := "/findings/" + url.PathEscape(id)
			if b := safeBack(r.FormValue("back")); b != "" {
				// Back to the list: name the finding so the banner can say which.
				q.Set("id", id)
				dest = b
			}
			sep := "?"
			if strings.Contains(dest, "?") {
				sep = "&"
			}
			http.Redirect(w, r, dest+sep+q.Encode(), http.StatusSeeOther)
			return
		}
		out := map[string]any{"finding": it, "message": s.reactMessage(r, reaction, it, pr)}
		if pr != nil {
			out["pull_request"] = pr
		}
		if reaction == graph.ReactionAccepted && it.Fix.HasChange() {
			out["patch"] = it.Fix.Patch
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// safeURL keeps only http(s) links, for links passed in a query.
func safeURL(u string) string {
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		return u
	}
	return ""
}

// safeBack allows going back to the findings list after a list action.
func safeBack(p string) string {
	if p == "/findings" || strings.HasPrefix(p, "/findings?") && !strings.Contains(p, "//") {
		return p
	}
	return ""
}

// diffRow is one rendered line of a patch.
type diffRow struct{ Class, Text string }

func diffRows(p string) []diffRow {
	var out []diffRow
	for _, l := range strings.Split(strings.TrimRight(p, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "---") || strings.HasPrefix(l, "+++"):
			continue
		case strings.HasPrefix(l, "@@"):
			out = append(out, diffRow{"hunk", l})
		case strings.HasPrefix(l, "+"):
			out = append(out, diffRow{"add", l})
		case strings.HasPrefix(l, "-"):
			out = append(out, diffRow{"del", l})
		default:
			out = append(out, diffRow{"ctx", l})
		}
	}
	return out
}

// previewRows is the changed lines of a patch, at most n of them, with one
// line of context around them. The list shows this; the finding's own page
// shows the whole change.
func previewRows(p string, n int) []diffRow {
	rows := diffRows(p)
	var keep []diffRow
	for i, r := range rows {
		if r.Class != "add" && r.Class != "del" {
			continue
		}
		if len(keep) == 0 && i > 0 && rows[i-1].Class == "ctx" {
			keep = append(keep, rows[i-1])
		}
		keep = append(keep, r)
		if len(keep) >= n {
			break
		}
	}
	if len(keep) == 0 {
		return nil
	}
	return keep
}

func originClass(o string) string {
	switch o {
	case "pre-merge+runtime":
		return "both"
	case "runtime":
		return "rt"
	}
	return "pm"
}

var recsHTML = `{{define "diff"}}<pre class="diff">{{range diffrows .}}<span class="{{.Class}}">{{.Text}}</span>{{end}}</pre>{{end}}
{{define "pricon"}}<svg class="pri" viewBox="0 0 16 16" aria-hidden="true"><circle cx="4" cy="3.5" r="1.6"/><circle cx="4" cy="12.5" r="1.6"/><circle cx="12" cy="12.5" r="1.6"/><path d="M4 5v6M12 11V6a2 2 0 0 0-2-2H8l2-2m-2 2 2 2"/></svg>{{end}}
{{define "originchip"}}<span class="chip origin {{originclass (print .)}}"><strong>{{.Label}}</strong></span>{{end}}
{{define "reccard"}}{{$e := ev0 .Finding}}<div class="card rec">
<div class="chips" style="margin-top:0">{{template "originchip" .Origin}}
{{with .Reaction}}<span class="chip">{{.Reaction}}{{with .Reason}} · {{.}}{{end}}</span>{{end}}
{{with route .Finding}}{{if ne .Key "runtime"}}<span class="chip route {{.Key}}" title="{{.Detail}}">{{.Label}}</span>{{end}}{{end}}
<span class="chip">weight {{printf "%.2f" .Weight}}</span><span class="chip code">{{.CheckID}}</span></div>
<h3><a href="/findings/{{.ID}}">{{.Name}}</a></h3>
<div class="muted">{{if .Location.File}}<span class="code">{{.Location.File}}:{{.Location.StartLine}}</span> in <strong>{{.Location.Symbol}}</strong>{{else}}{{$e.LinkDetail}}{{end}}
{{if .Location.Repo}} · {{.Location.Repo}}{{end}}</div>
<p style="margin:8px 0">{{.Risk}}</p>
{{range $i, $ev := .Evidence}}{{if lt $i 2}}{{with $ev}}<div class="seen"><strong>Seen in production:</strong> {{.Summary}}<div class="conf">{{.Service}}{{with .Window}} · {{.}}{{end}}{{if .LinkMethod}} · linked by {{.LinkMethod}}, confidence {{pct .Confidence}}{{end}}</div>
<div class="code" style="margin-top:4px">{{range $i, $r := stats .Stats}}{{if $i}} · {{end}}{{index $r 0}} <strong>{{index $r 1}}</strong>{{end}}</div></div>{{end}}{{end}}{{end}}
{{if gt (len .Evidence) 2}}<div class="conf">and {{sub (len .Evidence) 2}} more production signals on this code: see details</div>{{end}}
{{if .Fix.DropIn}}{{template "diff" .Fix.Patch}}{{else if .Fix}}<div class="muted"><strong>What to do:</strong> {{or .Fix.Guidance .Reasoning.WhyThisFix}}</div>{{else if .Reasoning.WhyThisFix}}<div class="muted"><strong>What to do:</strong> {{.Reasoning.WhyThisFix}}</div>{{end}}
{{template "recactions" .}}
</div>{{end}}
{{define "recrow"}}{{$e := ev0 .Finding}}<div class="row">
<div><span class="sev {{lower .Severity}}">{{.Severity}}</span></div>
<div><a class="t" href="/findings/{{.ID}}">{{.Name}}</a>
<div class="meta">{{if .Location.File}}<span class="code">{{.Location.File}}:{{.Location.StartLine}}</span>{{with .Location.Symbol}} in <strong>{{.}}</strong>{{end}}{{else}}{{$e.LinkDetail}}{{end}}{{with .Location.Repo}} · {{.}}{{end}}</div>
<div class="risk">{{.Risk}}</div>
{{if .Fix.DropIn}}{{with preview .Fix.Patch}}<pre class="diff preview">{{range .}}<span class="{{.Class}}">{{.Text}}</span>{{end}}</pre>{{end}}
{{else if .Fix}}{{with .Fix.Guidance}}<div class="muted guidance">{{.}}</div>{{end}}{{end}}
<div class="tags">{{with .Location.Branch}}<span class="tag state">branch {{.}}</span>{{end}}<span class="tag {{originclass (print .Origin)}}">{{.Origin.Label}}</span>{{with route .Finding}}{{if ne .Key "runtime"}}<span class="tag route {{.Key}}" title="{{.Detail}}">{{.Label}}</span>{{end}}{{end}}{{with .Reaction}}<span class="tag state">{{.Reaction}}{{with .Reason}} · {{reasonlabel .}}{{end}}</span>{{end}}{{with $e}}{{with .Summary}}<span class="tag">seen in production: {{.}}</span>{{end}}{{end}}</div></div>
<div class="icons">{{if not .Reaction}}<form method="post" action="/api/findings/{{.ID}}/accept"><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="/findings">
<button class="ib ok" type="submit" title="{{if and .GitHubOn .Fix.DropIn}}Accept: opens a fix pull request as you{{else}}Accept{{end}}" aria-label="Accept"><svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg></button></form>
<details class="pop"><summary class="ib no" title="Reject" aria-label="Reject"><svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg></summary>
<form method="post" action="/api/findings/{{.ID}}/reject" class="menu"><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="/findings"><div class="h">Reject because…</div>{{range .Reasons}}<button type="submit" name="reason" value="{{.}}">{{reasonlabel .}}</button>{{end}}</form></details>{{end}}
<a class="ib" href="/findings/{{.ID}}" title="Why, and the full change" aria-label="Details"><svg viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg></a></div>
</div>{{end}}
{{define "recactions"}}<div class="actions">
{{if not .Reaction}}<form method="post" action="/api/findings/{{.ID}}/accept" class="inline"><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="/findings">

<button type="submit">{{if .Fix.DropIn}}Accept{{else}}Accept guidance{{end}}</button></form>
<form method="post" action="/api/findings/{{.ID}}/reject" class="inline"><input type="hidden" name="format" value="html"><input type="hidden" name="back" value="/findings">
<select name="reason" aria-label="Reason">{{range rejectreasons}}<option value="{{.}}">{{reasonlabel .}}</option>{{end}}</select>

<button class="secondary" type="submit">Reject</button></form>{{end}}
<a href="/findings/{{.ID}}">Why →</a></div>{{end}}
{{define "recs"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Findings · {{.Product}}</title>{{template "style"}}</head><body data-autorefresh="30"><main class="wide">
{{template "nav" "findings"}}
<div class="pagehead"><div><h1>Findings</h1><div class="sub">Reliability findings in your code and in production, most urgent first.</div></div></div>
{{template "pribanner" (pricard .PRI .PRIRepo "repository" .PRIBack)}}
{{template "proteaser" .}}
{{template "actionbanner" .}}
<nav class="tabs">{{$v := .View}}{{$c := .Counts}}{{range .Views}}<a href="/findings?view={{.Key}}{{with $.Origin}}&origin={{.}}{{end}}{{with $.Repo}}&repo={{.}}{{end}}{{with $.Branch}}&branch={{.}}{{end}}" {{if eq $v .Key}}class="on"{{end}}>{{.Label}}{{with count $c .Key}} ({{.}}){{end}}</a>{{end}}</nav>
{{if eq .Done "batch"}}<div class="banner good"><strong>One pull request for {{.Scanned}} accepted fix(es) in {{.Repo}}.</strong> {{with .PR}}<a href="{{.}}">Open it on GitHub →</a>{{end}}{{if .SkippedN}} {{.SkippedN}} did not apply any more and were left out; each says why on its own page.{{end}}</div>{{end}}
{{template "autofixdone" .}}
{{template "bulkdone" .}}
{{template "gateblocked" .Gate}}
{{if eq .Done "scanned"}}<div class="banner good"><strong>Scanned {{.Repo}} at {{.Branch}}:</strong> {{.Scanned}} finding(s). The code was deleted after the scan.</div>{{end}}
{{template "repopicker" .RepoPicker}}
{{with .Architecture}}{{template "architecture" .}}{{end}}
{{with .Glance}}{{template "glance" .}}{{end}}
{{with .Pending}}{{range .}}{{if and $.GitHubOn .N}}<div class="prstrip">{{template "pricon"}} <span>{{.N}} accepted fix{{if ne .N 1}}es{{end}}{{if not $.Repo}} in <span class="code">{{.Repo}}</span>{{end}} not in a pull request yet.</span>
<form method="post" action="/api/findings/pr" class="inline"><input type="hidden" name="format" value="html"><input type="hidden" name="repo" value="{{.Repo}}"><button type="submit" class="linkbtn" data-busy="Opening…">Open one pull request</button></form></div>{{end}}{{end}}{{end}}
{{if .Branch}}<div class="filterbar"><span class="tag state">branch {{.Branch}}{{with .Repo}} · {{.}}{{end}}</span><a href="/findings?view={{.View}}{{with .Repo}}&repo={{urlquery .}}{{end}}">{{if .Repo}}Show all branches{{else}}Show all findings{{end}}</a><a href="/scan">Scan another branch</a></div>{{end}}
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
<div class="cardshead"><strong>{{.Matching}} matching finding{{if ne .Matching 1}}s{{end}}</strong>{{with .Pager}}{{if gt .Pages 1}} <span class="muted">· {{.Total}} rules</span>{{end}}{{end}}{{if eq .View "open"}}<span class="cardsgap"></span>{{template "autofixbtn" .}}{{template "bulkbtns" .}}{{end}}</div>
{{if gt .Pager.Pages 1}}<div class="pagertop">{{template "pager" .Pager}}</div>{{end}}
<div class="rcards">{{range .Cards}}{{template "rulecard" .}}{{else}}<div class="card empty">Nothing here. {{with .OutOfReach}}You are signed in as {{.}}, and that sign-in does not reach <span class="code">{{$.Repo}}</span>, so any findings it has are hidden. Check your repositories on <a href="/integrations">Connect</a>, or see <a href="/findings">all findings</a>.{{else}}{{if .Repo}}Try another repository or <a href="/findings">all findings</a>.{{else}}Scan a branch on <a href="/scan">Pre-Merge</a>.{{end}}{{end}}</div>{{end}}</div>
{{template "pager" .Pager}}
</main></body></html>{{end}}
{{define "actionbanner"}}{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{if eq .Done "accepted"}}<div class="banner good"><strong>Accepted{{with .DoneID}} <a href="/findings/{{.}}" class="code">{{.}}</a>{{end}}.</strong> {{with .PR}}<a href="{{.}}">Pull request opened</a>{{with $.PRNote}}: {{.}}{{end}}.{{else}}See the finding for the change to apply.{{end}}</div>{{end}}
{{if eq .Done "rejected"}}<div class="banner good"><strong>Rejected{{with .DoneID}} <a href="/findings/{{.}}" class="code">{{.}}</a>{{end}}.</strong> It is listed under Rejected and in <a href="/contributions">Rejected findings → your rules</a>, where you can correct its rule.</div>{{end}}{{end}}
{{define "rec"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}} finding</title>{{template "style"}}</head><body><main style="max-width:1100px">
{{template "nav" "findings"}}
<p><a href="/findings">← All findings</a></p>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{template "gateblocked" .Gate}}
{{with .Reverted}}<div class="banner">Revert pull request opened: <a href="{{.}}">{{.}}</a>. It merges once the repository's checks and reviews pass.</div>{{end}}
{{with .Item}}
{{if eq $.Done "accepted"}}<div class="banner good"><strong>Accepted.</strong> {{if $.PRURL}}<a href="{{$.PRURL}}">Pull request opened</a>{{with $.PRNote}}: {{.}}{{end}}.{{else if .Fix.DropIn}}Apply the change in your checkout with <span class="code">{{$.Binary}} fix accept {{.ID}}</span>, or <a href="/api/findings/{{.ID}}/patch">download the patch</a>.{{else}}Follow the guidance below.{{end}}</div>{{end}}
{{with $.FixPR}}<div class="banner">Fix pull request <a href="{{.URL}}">{{.Repo}}#{{.Number}}</a>: <strong>{{.State}}</strong>{{if eq .State "open"}}{{if .AutoMerge}}, merges by itself once the repository's checks pass{{else}}, waiting for review{{end}}{{end}}{{with .OpenedBy}} · opened by {{.}}{{end}}.</div>{{end}}{{with $.Safety}}{{template "safetytl" .}}{{end}}
{{if eq $.Done "rejected"}}<div class="banner good"><strong>Rejected.</strong> It is hidden from the open list and comes back only if this code changes. It is listed under Rejected.</div>{{end}}
{{with .Reaction}}{{if eq .Reaction "rejected"}}{{if or (eq .Reason "false-positive") (eq .Reason "fix-wrong") (eq .Reason "not-applicable") (eq .Reason "handled-elsewhere")}}<div class="banner">You rejected this finding. Help make the rule more precise: <a href="/contributions/new?from=finding:{{$.Item.ID}}">contribute it as {{if eq .Reason "fix-wrong"}}a wrong-fix report{{else}}a negative example{{end}}</a>.</div>{{end}}{{end}}{{end}}
<div class="chips"><span class="sev {{lower .Severity}}">{{.Severity}}</span>{{template "confpill" $.Conf}}{{template "originchip" .Origin}}{{with route .Finding}}{{if ne .Key "runtime"}}<span class="chip route {{.Key}}">{{.Label}}</span>{{end}}{{end}}{{with .Reaction}}<span class="chip">{{.Reaction}}{{with .Reason}} · {{.}}{{end}}</span>{{end}}<span class="chip code">{{.ID}}</span></div>
<h1>{{.Name}}</h1>
{{with route .Finding}}<div class="muted howmade">{{.Detail}}</div>{{end}}
<div class="muted">{{if .Location.File}}<span class="code">{{.Location.File}}:{{.Location.StartLine}}</span> in <strong>{{.Location.Symbol}}</strong>{{end}}{{if .Location.Repo}} · {{.Location.Repo}}{{end}}{{with .Location.Branch}} · branch <strong>{{.}}</strong>{{end}}</div>
{{with $.Elsewhere}}<div class="banner">Seen elsewhere: the same check flags code in {{range $i, $n := .}}{{if $i}}, {{end}}<strong>{{$n}}</strong>{{end}}.</div>{{end}}
{{with .Model}}{{if .Verdict}}<div class="chips"><span class="chip">{{product}} Agent: {{if eq .Verdict "confirmed"}}verified{{else if eq .Verdict "doubtful"}}doubts it{{else}}{{.Verdict}}{{end}}{{with .Reason}} · {{.}}{{end}}</span></div>{{end}}{{end}}
{{with $.Asked}}<div class="banner" id="agent-asked">{{.}}</div>{{end}}
{{with .Investigation}}{{with .Agent}}<div class="banner" id="agent-note">{{.}}{{if $.CanAsk}} <form method="post" action="/api/findings/{{$.Item.ID}}/agent" style="display:inline;margin-left:8px"><input type="hidden" name="format" value="html"><button class="secondary compact" type="submit" id="ask-agent">Ask {{product}} Agent now</button></form>{{end}}</div>{{end}}{{end}}
{{with .Investigation}}{{if or .Cause .Suspects}}<h2>What production points at</h2>
<div class="card" id="investigation">{{with .Cause}}<p style="margin-top:0"><strong>{{.}}</strong></p>{{end}}
{{with .Clues}}<div class="muted" style="margin-bottom:4px">Evidence from traces, exceptions and logs</div><ul style="margin-top:0">{{range .}}<li><span class="code">{{.File}}{{if .Line}}:{{.Line}}{{end}}</span>{{with .Symbol}} in <strong>{{.}}</strong>{{end}}: {{.Detail}} <span class="muted">· weight {{pct .Weight}}</span></li>{{end}}</ul>{{end}}
{{with .Suspects}}<div class="muted" style="margin-bottom:4px">Likely causes, best first</div><table><tr><th>Function</th><th class="num">Score</th><th>Why</th></tr>{{range .}}<tr><td><span class="code">{{.File}}{{if .Line}}:{{.Line}}{{end}}</span>{{with .Symbol}} <strong>{{.}}</strong>{{end}}</td><td class="num">{{pct .Score}}</td><td>{{range $i, $w := .Why}}{{if $i}}; {{end}}{{$w}}{{end}}</td></tr>{{end}}</table>{{end}}
{{with .AlsoHere}}<div class="muted" style="margin:8px 0 4px">Also in this code, not the cause: these findings are about something else, so they are not offered as this problem's fix</div><ul style="margin-top:0">{{range .}}<li><a href="/findings/{{.FindingID}}">{{.CheckID}}</a> · <span class="code">{{.File}}{{if .Line}}:{{.Line}}{{end}}</span>{{with .Symbol}} in <strong>{{.}}</strong>{{end}}</li>{{end}}</ul>{{end}}
{{with .Changes}}<p class="muted" style="margin-bottom:0">{{.}}</p>{{end}}</div>{{end}}{{end}}
{{$fid := .ID}}{{with .Review}}<h2 id="cicd">CI/CD check</h2><div class="card gatereview"><p style="margin-top:0"><strong>The check scored the changes {{.Score}}% (it needs {{.Threshold}}%).</strong>{{with .Summary}} {{.}}{{end}}</p>
{{if .Issues}}<ul class="gateissues">{{range .Issues}}<li><span class="tag">{{.Severity}}</span> <span class="code">{{.File}}{{if .Line}}:{{.Line}}{{end}}</span> {{.Problem}}{{with .Recommendation}}<br><em>Recommendation:</em> {{.}}{{end}}</li>{{end}}</ul>{{end}}
{{if .CorrectedPatch}}<div class="muted">Corrected fix · {{if .CorrectedChecked}}checked against the file{{else}}not checked against the file{{with .CorrectedNote}}: {{.}}{{end}}{{end}}{{if .Chosen}} · <strong>in use</strong>{{end}}</div>{{template "diff" .CorrectedPatch}}
<form method="post" action="/api/findings/{{$fid}}/gate-fix" class="inline"><input type="hidden" name="format" value="html">{{if .Chosen}}<input type="hidden" name="use" value="original"><button class="secondary" type="submit">Use the original fix instead</button>{{else}}<input type="hidden" name="use" value="corrected"><button type="submit">Use the corrected fix</button>{{end}}</form>{{end}}</div>{{end}}
{{if .Fix.DropIn}}<h2>The change</h2>{{template "diff" .Fix.Patch}}<p class="muted">Unverified until your build and tests run with it. <a href="/api/findings/{{.ID}}/patch">Download patch</a></p>{{end}}
{{if and .Fix (eq .Fix.Kind "ai-draft")}}{{if and .Review .Review.Chosen}}<h2>The corrected change</h2>{{template "diff" .Fix.Patch}}<p class="muted">Written by the CI/CD check; it is checked again before a pull request opens.</p>{{else}}<h2>Change drafted by {{product}} Agent</h2>{{template "diff" .Fix.Patch}}<p class="muted">Passed the same checks as a rule's fix; run your tests before merging.</p>{{end}}{{end}}
{{with .Model}}{{with .AlternativeFix}}<h2>Alternative change by {{product}} Agent</h2>{{template "diff" .Patch}}<p class="muted">{{product}} Agent judged the rule's fix a poor match here; that fix is unchanged.</p>{{end}}{{end}}
{{with $.Connects}}{{template "connects" .}}{{end}}<h2>Why</h2>
{{template "whycards" $.Why}}
<details class="card fulltrail"><summary>Full reasoning trail</summary><ol class="trail">{{range $.Trail}}<li><strong>{{.Title}}</strong>{{range .Lines}}<div>{{.}}</div>{{end}}</li>{{end}}</ol></details>
{{if not .Reaction}}<h2>Your decision</h2>
<div class="card"><div class="muted" style="margin-bottom:10px">{{if .Fix.HasChange}}{{if $.GitHubOn}}Accept opens a pull request with the fix. It merges once your checks pass.{{else}}Accept gives you the change to apply.{{end}}{{else}}Accept and follow the guidance.{{end}}</div>
<div class="icons" style="gap:8px"><form method="post" action="/api/findings/{{.ID}}/accept"><input type="hidden" name="format" value="html"><button type="submit">{{if and $.GitHubOn .Fix.HasChange}}Accept and open pull request{{else}}Accept{{end}}</button></form>
<details class="pop"><summary class="btn secondary" style="cursor:pointer">Reject…</summary>
<form method="post" action="/api/findings/{{.ID}}/reject" class="menu" style="left:0;right:auto"><input type="hidden" name="format" value="html"><div class="h">Reject because…</div>{{range $.Reasons}}<button type="submit" name="reason" value="{{.}}">{{reasonlabel .}}</button>{{end}}
<input type="text" name="note" maxlength="500" placeholder="Note (optional, stays here)" aria-label="Note"></form></details></div></div>{{end}}
</div>
{{end}}
</main></body></html>{{end}}`

func reasonLabel(r string) string {
	switch r {
	case "not-applicable":
		return "Not applicable here"
	case "handled-elsewhere":
		return "Handled elsewhere"
	case "fix-wrong":
		return "The fix is wrong"
	case "false-positive":
		return "False positive: the code is fine"
	}
	return "Other"
}

func countFor(c book.Counts, view string) int {
	switch view {
	case "open":
		return c.Open
	case "seen":
		return c.Seen
	case "runtime":
		return c.Runtime
	case "pre-merge":
		return c.PreMerge
	case "accepted":
		return c.Accepted
	case "rejected":
		return c.Rejected
	}
	return 0
}

// reactMessage says in one line what an Accept or Reject did, for the
// pop-up on the Code page.
func (s *server) reactMessage(r *http.Request, reaction string, it *book.Item, pr *fixpr.Record) string {
	if reaction != graph.ReactionAccepted {
		return "Rejected. It is hidden from the open list."
	}
	switch {
	case pr != nil && pr.Joined:
		n := 0
		if s.cfg.FixPRs != nil {
			if rs, err := s.cfg.FixPRs.List(); err == nil {
				for _, x := range rs {
					if x.URL == pr.URL {
						n++
					}
				}
			}
		}
		return fmt.Sprintf("Accepted. Added to pull request #%d (%d fixes for %s).", pr.Number, max(n, 2), firstOr(pr.Base, "this branch"))
	case pr != nil && pr.Existing:
		return fmt.Sprintf("Accepted. Its pull request #%d is already open.", pr.Number)
	case pr != nil:
		return fmt.Sprintf("Accepted. Opened pull request #%d into %s; later fixes for that branch go into it too.", pr.Number, firstOr(pr.Base, "the branch"))
	case it != nil && it.Fix.HasChange() && s.app() != nil && s.githubSession(r) == nil:
		return "Accepted. Sign in with GitHub to have it opened as a pull request."
	case it != nil && it.Fix.HasChange():
		return "Accepted. Apply the change, or connect GitHub to get a pull request."
	}
	return "Accepted. Follow the guidance; there is no code change to make."
}

// findingsBack is this page's own address without the one-time banners, so
// the PRI page's Back button returns to exactly the view the card was
// opened from: the same repository, branch and filters.
func findingsBack(q url.Values) string {
	v := url.Values{}
	for k, vals := range q {
		switch k {
		case "done", "problem", "id", "pr", "prnote", "n", "skipped", "na", "nr", "gate":
			continue
		}
		v[k] = append([]string{}, vals...)
	}
	if len(v) == 0 {
		return "/findings"
	}
	return "/findings?" + v.Encode()
}
