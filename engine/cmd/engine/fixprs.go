package main

// Fix pull requests in the running engine: Accept opens one as the signed-in
// person (fixpr), they are kept in the data folder, logged for the
// dashboard, and their status is checked on GitHub with the app's own
// installation token, so merges show up without anyone signed in.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/ui"
)

type fixPRService struct {
	store *fixpr.Store
	gh    *ghapp.Store
	recs  *book.Book
	eval  *rules.Evaluator
	rules func() ([]*rules.Check, string)
	evlog *events.Store
	// changed is told when a pull request merged or closed (the PRI counts
	// an accepted fix again once its pull request is closed unmerged).
	changed func()
	// failed is told when a fix pull request could not be opened (counted
	// for the learning signals, never with the reason's text).
	failed func()
}

func (s *fixPRService) fail() {
	if s.failed != nil {
		s.failed()
	}
}

var _ ui.FixPRs = (*fixPRService)(nil)

func (s *fixPRService) Open(ctx context.Context, it *book.Item, token, login, link string) (*fixpr.Record, error) {
	a := s.gh.App()
	if a == nil {
		return nil, errors.New("GitHub is not connected")
	}
	checks, version := s.rules()
	var check *rules.Check
	for _, c := range checks {
		if c.ID == it.CheckID {
			check = c
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	src := "template"
	if it.Fix != nil && it.Fix.Kind == "ai-draft" {
		src = "ai-drafted"
	}
	rec, err := fixpr.Open(ctx, fixpr.Request{Finding: it.Finding, Check: check, Eval: s.eval, RulesVersion: version,
		Hosts: a.Hosts(), Token: token, Login: login, Link: link, FixSource: src, OpenPRs: s.store.OpenPulls()})
	if err != nil {
		s.fail()
		return nil, err
	}
	return rec, s.Record(*rec)
}

// OpenOn opens (or adds to) the fix request on GitLab or Bitbucket.
func (s *fixPRService) OpenOn(ctx context.Context, it *book.Item, f fixpr.Forge, login, link string) (*fixpr.Record, error) {
	checks, version := s.rules()
	var check *rules.Check
	for _, c := range checks {
		if c.ID == it.CheckID {
			check = c
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	src := "template"
	if it.Fix != nil && it.Fix.Kind == "ai-draft" {
		src = "ai-drafted"
	}
	rec, err := fixpr.OpenOn(ctx, fixpr.Request{Finding: it.Finding, Check: check, Eval: s.eval, RulesVersion: version,
		Login: login, Link: link, FixSource: src, OpenPRs: s.store.OpenPulls()}, f)
	if err != nil {
		s.fail()
		return nil, err
	}
	return rec, s.Record(*rec)
}

// RefreshOn checks a host's open requests as the person signed in there.
func (s *fixPRService) RefreshOn(ctx context.Context, f fixpr.Forge, canRead func(repo string) bool) error {
	changed, err := s.store.RefreshOn(ctx, f, canRead)
	for _, r := range changed {
		s.log(r.State, r)
	}
	if len(changed) > 0 && s.changed != nil {
		s.changed()
	}
	return err
}

// OpenBatch opens one pull request for several accepted findings in one
// repository, instead of one pull request each.
func (s *fixPRService) OpenBatch(ctx context.Context, items []*book.Item, token, login string, link func(id string) string) (*fixpr.BatchResult, error) {
	a := s.gh.App()
	if a == nil {
		return nil, errors.New("GitHub is not connected")
	}
	checks, version := s.rules()
	byID := map[string]*rules.Check{}
	for _, c := range checks {
		byID[c.ID] = c
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var rs []fixpr.Request
	for _, it := range items {
		src := "template"
		if it.Fix != nil && it.Fix.Kind == "ai-draft" {
			src = "ai-drafted"
		}
		l := ""
		if link != nil {
			l = link(it.ID)
		}
		rs = append(rs, fixpr.Request{Finding: it.Finding, Check: byID[it.CheckID], Eval: s.eval, RulesVersion: version,
			Hosts: a.Hosts(), Token: token, Login: login, Link: l, FixSource: src})
	}
	res, err := fixpr.OpenBatch(ctx, rs)
	if err != nil {
		s.fail()
		return res, err
	}
	for _, rec := range res.Records {
		if err := s.Record(rec); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (s *fixPRService) Record(rec fixpr.Record) error {
	isNew, err := s.store.Put(rec)
	if err != nil || !isNew {
		return err
	}
	s.log("opened", rec)
	return nil
}

func (s *fixPRService) log(label string, rec fixpr.Record) {
	if s.evlog == nil {
		return
	}
	data := map[string]any{"number": rec.Number, "url": rec.URL, "fix_source": rec.FixSource, "auto_merge": rec.AutoMerge}
	if h := rec.HoursToMerge(); h > 0 {
		data["hours_to_merge"] = h
	}
	_ = s.evlog.Add(events.Event{Kind: events.KindFixPR, Label: label, Repo: rec.Repo, CheckID: rec.CheckID, Category: rec.Category,
		Actor: rec.OpenedBy, Source: "run", Detail: rec.URL, Data: data})
}

func (s *fixPRService) List() ([]fixpr.Record, error)      { return s.store.List() }
func (s *fixPRService) ForFinding(id string) *fixpr.Record { return s.store.ForFinding(id) }

func (s *fixPRService) Refresh(ctx context.Context) error {
	a := s.gh.App()
	if a == nil {
		return errors.New("GitHub is not connected")
	}
	cl := ghapp.NewClient(a.Hosts())
	changed, err := s.store.Refresh(ctx, a.Hosts(), func(ctx context.Context, repo string) (string, error) {
		return cl.InstallationToken(ctx, a, repo)
	})
	for _, r := range changed {
		s.log(r.State, r)
	}
	return err
}

// watch checks open pull requests every interval while the engine runs.
func (s *fixPRService) watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.gh.App() == nil {
				continue
			}
			rs, _ := s.store.List()
			open := false
			for _, r := range rs {
				open = open || r.State == fixpr.StateOpen
			}
			if open {
				c, cancel := context.WithTimeout(ctx, 2*time.Minute)
				_ = s.Refresh(c)
				cancel()
			}
		}
	}
}

// branchScanner scans branches for the console (Scan a branch).
type branchScanner struct {
	store *ghscan.Store
	gh    *ghapp.Store
	eval  *rules.Evaluator
	rules func() ([]*rules.Check, string)
	evlog *events.Store
	// assist runs model assist over a branch scan's findings. Nil when no
	// model is configured, which is why the console offers the choice only
	// when AssistAvailable says so.
	assist    func(ctx context.Context, idx *indexer.Index, root string, fs []finding.Finding) ([]finding.Finding, string)
	modelName string
	// running is the scans going on now, keyed repo@branch. A scan runs in
	// the background so that leaving the page does not kill it: tied to the
	// request, navigating away cancelled the context and the scan died
	// halfway with nothing to show for it.
	running *runningScans
	// changed is called when the list of scanned branches changed (a scan
	// finished, or one was removed), so what depends on it, such as the PRI
	// sync to Tomosu cloud, can refresh. Nil when nothing needs to know. It
	// must not block.
	changed func()
	// cleanup clears what the app kept about a removed branch or repository.
	cleanup scanCleanup
}

type runningScans struct {
	mu sync.Mutex
	m  map[string]ghscan.Running
}

func newRunningScans() *runningScans { return &runningScans{m: map[string]ghscan.Running{}} }

// start claims a repository and branch, or says who already has it.
func (r *runningScans) start(v ghscan.Running) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := v.Repo + "@" + v.Branch
	if _, busy := r.m[k]; busy {
		return false
	}
	r.m[k] = v
	return true
}

// progress records how far a running scan has got (never backwards).
func (r *runningScans) progress(repo, branch, stage string, pct int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := repo + "@" + branch
	if v, ok := r.m[k]; ok {
		v.Stage = stage
		if pct > v.Pct {
			v.Pct = pct
		}
		r.m[k] = v
	}
}

func (r *runningScans) done(repo, branch string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m, repo+"@"+branch)
}

func (r *runningScans) list() []ghscan.Running {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ghscan.Running, 0, len(r.m))
	for _, v := range r.m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// AssistAvailable reports whether a model is configured, so the scan page
// can offer model assist instead of a checkbox that would do nothing.
func (b branchScanner) AssistAvailable() bool { return b.assist != nil }

// ModelName is the provider and model a scan would ask.
func (b branchScanner) ModelName() string { return b.modelName }

func (b branchScanner) hosts() (ghapp.Hosts, error) {
	a := b.gh.App()
	if a == nil {
		return ghapp.Hosts{}, errors.New("GitHub is not connected")
	}
	return a.Hosts(), nil
}

func (b branchScanner) Branches(ctx context.Context, token, repo string) ([]ghscan.Branch, string, error) {
	h, err := b.hosts()
	if err != nil {
		return nil, "", err
	}
	return ghscan.Branches(ctx, h, token, repo)
}

// Running lists the scans going on now.
func (b branchScanner) Running() []ghscan.Running { return b.running.list() }

// Start begins a scan and returns. The work carries on in the background
// with a context of its own, so the person who started it can go and look
// at something else, and a scan of a large repository is not lost to a
// click. One scan per repository and branch at a time.
func (b branchScanner) Start(token, repo, branch, by string, assist bool) error {
	return b.StartWith(ui.ScanStart{Token: token, Repo: repo, Branch: branch, By: by, Assist: assist})
}

// StartWith is Start with every option: a public repository is read from
// the given GitHub without the app.
func (b branchScanner) StartWith(q ui.ScanStart) error {
	token, repo, branch, by, assist := q.Token, q.Repo, q.Branch, q.By, q.Assist
	var h ghapp.Hosts
	if q.Hosts != nil {
		h = *q.Hosts
	} else if q.Source == nil {
		var err error
		if h, err = b.hosts(); err != nil {
			return err
		}
	}
	if !b.running.start(ghscan.Running{Repo: repo, Branch: branch, By: by, At: time.Now(), Assist: assist, Stage: "Starting", Visibility: q.Visibility}) {
		return fmt.Errorf("%s at %s is already being scanned", repo, branch)
	}
	checks, version := b.rules()
	req := ghscan.Request{Hosts: h, Token: token, Repo: repo, Branch: branch, By: by, Checks: checks, RulesVersion: version, Eval: b.eval,
		Visibility: q.Visibility, Progress: func(stage string, pct int) { b.running.progress(repo, branch, stage, pct) },
		Source: q.Source, Host: q.Host}
	if assist && b.assist != nil {
		req.Assist = b.assist
	}
	go func() {
		defer b.running.done(repo, branch)
		started := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
		defer cancel()
		sc, err := ghscan.Run(ctx, req)
		// The person's code host, so their key matches their sign-in.
		host := firstNonEmpty(q.Host, "github")
		if err != nil {
			if b.evlog != nil {
				d := map[string]any{"failed": true, "duration_ms": float64(time.Since(started).Milliseconds()), "actor_host": host}
				if q.Visibility != "" {
					d["visibility"] = q.Visibility
				}
				_ = b.evlog.Add(events.Event{Kind: events.KindScan, Repo: repo, Source: "branch scan", Actor: by, Label: branch,
					Detail: "branch " + branch + " failed: " + err.Error(), Data: d})
			}
			return
		}
		if b.evlog != nil {
			d := snapshotOf(sc.Findings)
			d["branch"], d["files"] = branch, sc.Files
			d["duration_ms"], d["actor_host"] = float64(time.Since(started).Milliseconds()), host
			if q.Visibility != "" {
				d["visibility"] = q.Visibility
			}
			_ = b.evlog.Add(events.Event{Kind: events.KindScan, Repo: repo, Source: "branch scan", Actor: by, Label: branch, Detail: "branch " + branch, Count: len(sc.Findings), Data: d})
		}
		_ = b.store.Put(*sc)
		if b.changed != nil {
			b.changed()
		}
	}()
	return nil
}

// scanTimeout is how long a branch scan may take before it is given up on,
// model assist and all.
const scanTimeout = 30 * time.Minute

func (b branchScanner) Scans() []ghscan.Scan { return b.store.List() }
func (b branchScanner) Remove(id string) error {
	err := b.store.Remove(id)
	if err == nil && b.changed != nil {
		b.changed()
	}
	return err
}
