// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Learning signals: facts about how rules, fixes, Tomosu Agent and the
// product fare, and what each person did under a look-alike key, built from
// the engine's own operations log and sent to Tomosu cloud every hour with no
// sign-in (JSON over HTTPS), or written to the outbox for an engine with no
// connection. With identity on (cloud.channels.identity, the default) they
// also carry the logins, user ids and names of the people who use the engine,
// their organizations and the names of public repositories. `signals show`
// prints exactly what the next upload holds. On by default;
// `cloud.channels.signals: false`, DO_NOT_TRACK=1, cloud.enabled: false and
// `cloud off` turn it off. While it is off, nothing recorded is kept for later.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/autofix"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/cloudlink"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/signals"
	"github.com/tomosuai/tomosu/engine/ui"
)

// signalsService builds and sends learning signals.
type signalsService struct {
	dataDir string
	evlog   *events.Store
	store   *signals.Store
	link    *cloudclient.Link
	cfg     func() *config.Config
	// known says a rule id is in the catalogue (community or Pro).
	known        func(string) bool
	ruleInfo     func(string) (string, int, bool)
	rulesVersion func() string
	health       func() []ui.HealthCheck
	outcomes     func() (kept, reverted int)
	// outcomesByCheck is the same per rule id.
	outcomesByCheck func() (kept, reverted map[string]int)
	// integrations is how the running engine is set up (nil in one-shot
	// commands, which then send no integrations group).
	integrations func() signals.Integrations
	// The detailed sections, read from the running engine (nil in one-shot
	// commands): open and decided findings, runtime, rules and the graph.
	findings func() []signals.FindingFact
	runtime  func() *signals.RuntimeStats
	rules    func() *signals.RulesStats
	graph    func() *signals.GraphStats
	// public are the repositories known to be public (set by identity);
	// hosts the code host of each known login (lowercase).
	public map[string]bool
	hosts  map[string]string
	// mu keeps an upload, an export and a skip from overlapping, so a
	// change to what may be sent (Switch) never lands in the middle of one.
	mu sync.Mutex
}

// identityOn says the identity part may be sent: the learning signals may,
// and cloud.channels.identity is on (the default).
func (s *signalsService) identityOn() bool {
	return identityAllowed(s.cfg(), s.dataDir)
}

// identity brings the kept people and public repositories up to date with
// these events and, when identity is on, returns the identity section:
// people, the GitHub App's organizations and public repositories. The first
// time, the whole operations log is read, but only with identity on: people
// and repositories seen while it is off are used for this payload's
// look-alike names and never kept, so turning identity on later sends none
// of them.
func (s *signalsService) identity(es []events.Event) *signals.Identity {
	on := s.identityOn()
	st := s.store.IdentityState()
	if !on {
		// Work on a copy: nothing seen now is kept.
		kept := st
		st.People, st.Public = map[string]signals.Person{}, map[string]bool{}
		for k, v := range kept.People {
			st.People[k] = v
		}
		for k, v := range kept.Public {
			st.Public[k] = v
		}
	}
	actors := map[string]signals.Seen{}
	if !st.Initialized && s.evlog != nil {
		if on {
			if all, err := s.evlog.Query(events.Filter{}); err == nil {
				signals.PublicFromEvents(st.Public, all)
				signals.ActorsFromEvents(actors, all)
			}
		}
		st.Initialized = true
	}
	signals.PublicFromEvents(st.Public, es)
	signals.ActorsFromEvents(actors, es)
	for login, seen := range actors {
		k := strings.ToLower(login)
		host := seen.Host
		if host == "" {
			// An event without a host: the person already known by that
			// login on GitLab or Bitbucket, else GitHub.
			for _, h := range []string{"gitlab", "bitbucket"} {
				if _, ok := st.People[h+":"+k]; ok {
					if _, gh := st.People[k]; !gh {
						host = h
					}
				}
			}
		}
		if host != "" && host != "github" {
			k = host + ":" + k
		}
		p := st.People[k]
		if p.Login == "" {
			p.Login = login
		}
		if p.Host == "" {
			p.Host = firstNonEmpty(host, "github")
		}
		if d := seen.At.UTC().Format("2006-01-02"); d > p.LastSeen {
			p.LastSeen = d
		}
		st.People[k] = p
	}
	if on {
		_ = s.store.SetIdentityState(st)
	} else {
		// Only the note that the history was not read is kept.
		kept := s.store.IdentityState()
		if !kept.Initialized {
			kept.Initialized = true
			_ = s.store.SetIdentityState(kept)
		}
	}
	s.public = st.Public
	s.hosts = map[string]string{}
	for _, p := range st.People {
		l := strings.ToLower(p.Login)
		if p.Host == "github" || s.hosts[l] == "" {
			s.hosts[l] = p.Host
		}
	}
	if !on {
		return nil
	}
	id := &signals.Identity{}
	for _, p := range st.People {
		id.People = append(id.People, p)
	}
	for name := range st.Public {
		id.PublicRepositories = append(id.PublicRepositories, signals.PublicRepo{Name: name})
	}
	gh := ghapp.OpenStore(s.dataDir)
	for _, a := range gh.Known() {
		id.Organizations = append(id.Organizations, signals.Org{Login: a.Owner, Type: a.OwnerType, Host: "github"})
	}
	if a := gh.App(); a != nil {
		id.Organizations = append(id.Organizations, signals.Org{Login: a.Owner, Type: a.OwnerType, Host: "github"})
	}
	// GitLab groups and Bitbucket workspaces, from the people who signed in there.
	for _, o := range s.store.ForgeOrgs() {
		id.Organizations = append(id.Organizations, o)
	}
	return id
}

func newSignals(dataDir string, evlog *events.Store, link *cloudclient.Link, cfg func() *config.Config) *signalsService {
	return &signalsService{dataDir: dataDir, evlog: evlog, store: signals.OpenStore(dataDir), link: link, cfg: cfg}
}

// on says the learning signals may be sent: the cloud is on, DO_NOT_TRACK
// is not set and cloud.channels.signals is on (the default).
func (s *signalsService) on() bool {
	return signalsAllowed(s.cfg(), s.dataDir)
}

// settingNames are the setting keys a payload may name (never their values).
func settingNames() map[string]bool {
	m := map[string]bool{}
	for _, k := range config.Keys() {
		m[k] = true
	}
	return m
}

// Build makes the next payload and returns the last event id it covers.
func (s *signalsService) Build() (signals.Payload, int64, error) {
	cur := s.store.Cursor()
	var es []events.Event
	if s.evlog != nil {
		var err error
		if es, err = s.evlog.Query(events.Filter{AfterID: cur.LastID}); err != nil {
			return signals.Payload{}, 0, err
		}
	}
	last := cur.LastID
	for _, e := range es {
		if e.ID > last {
			last = e.ID
		}
	}
	in := signals.Input{Events: es, Known: s.known, Since: cur.LastAt, Until: time.Now(), EngineVersion: brand.Version,
		Usage: s.store.Usage(), SettingNames: settingNames()}
	if in.Since.IsZero() && len(es) > 0 {
		in.Since = es[0].At
	}
	if s.link != nil {
		if id, err := s.link.Identity(); err == nil {
			// The signals are keyed by the install key: the system key (one per computer, the same for every
			// clone and data folder), or the install's random id with cloud.machine_key: false. The salt that
			// makes repository look-alike names stays this install's own.
			in.InstallID, in.Salt = firstNonEmpty(s.link.InstallKey(), id.InstallID), id.Salt
			// The engine id says which folder this engine was started from (one per computer and folder).
			if wd, err := os.Getwd(); err == nil {
				in.EngineID = cloudclient.EngineID(in.InstallID, wd)
			}
		}
	}
	if in.InstallID == "" {
		return signals.Payload{}, 0, errors.New("this engine has no install identity yet")
	}
	if s.rulesVersion != nil {
		in.RulesVersion = s.rulesVersion()
	}
	in.Context = signals.Context{OS: runtime.GOOS, Arch: runtime.GOARCH, RunsIn: runsIn(), Plan: "community"}
	if ciHost() != "" {
		in.Context.RunsIn = "ci"
	}
	if s.evlog != nil {
		repos, svcs, _ := s.evlog.Facets()
		in.Context.Repos, in.Context.Services = len(repos), len(svcs)
	}
	signedIn := false
	if s.link != nil {
		st := s.link.Status()
		signedIn = st.SignedIn && !st.Expired
		if st.SignedIn && st.Plan == cloudclient.PlanPro {
			in.Context.Plan = "pro"
		}
	}
	in.Lifecycle = s.lifecycle(es, signedIn)
	in.Identity = s.identity(es)
	in.Public, in.PersonHost = s.public, s.hosts
	in.TeamSalt = s.store.TeamSalt()
	in.RuleInfo = s.ruleInfo
	if s.outcomesByCheck != nil {
		in.KeptByCheck, in.RevertedByCheck = s.outcomesByCheck()
	}
	if s.findings != nil {
		in.Findings = s.findings()
	}
	var runtimeTotals *signals.RuntimeStats
	if s.runtime != nil {
		if raw := s.runtime(); raw != nil {
			// Item and span counts are sent as the change since the last
			// confirmed upload, so a restart or a missed upload never
			// double-counts or loses them.
			tot := *raw
			runtimeTotals = &tot
			d := s.store.RuntimeBaseline().Since(*raw)
			in.Runtime = &d
		}
	}
	if s.rules != nil {
		in.Rules = s.rules()
	}
	if s.graph != nil {
		in.Graph = s.graph()
	}
	if s.integrations != nil {
		i := s.integrations()
		i.SignedIn = signedIn
		in.Integrations = signals.CleanIntegrations(i)
	}
	if c := s.cfg(); c != nil && c.LLM.Enabled {
		in.Context.AgentProvider = c.ModelsConfig().Provider
	}
	if s.health != nil {
		for _, h := range s.health() {
			in.Setup = append(in.Setup, signals.SetupCheck{Name: h.Name, Status: h.Status})
		}
	}
	if s.outcomes != nil {
		in.Kept, in.Reverted = s.outcomes()
	}
	// The engine's calls to Tomosu cloud since the last accepted upload,
	// including the ones that never reached it.
	in.CloudLink = cloudlink.Snapshot()
	p := signals.Build(in)
	p.RuntimeTotals = runtimeTotals
	return p, last, nil
}

// signalsSummary says what a payload held, in plain words, for the audit
// report: with identity on, that it named people.
func signalsSummary(p signals.Payload) string {
	counts := fmt.Sprintf("%d rule%s, %d scan%s, %d agent run%s, %d look-alike name%s, page use and %d setup checks",
		len(p.Rules), pl(len(p.Rules)), p.Scans.Scans, pl(p.Scans.Scans), p.Agent.Runs, pl(p.Agent.Runs), len(p.Targets), pl(len(p.Targets)), len(p.Setup))
	if id := p.Identity; id != nil && (len(id.People) > 0 || len(id.Organizations) > 0 || len(id.PublicRepositories) > 0) {
		return fmt.Sprintf("Counts (%s) and, with identity on, the logins and names of people who use the engine (%d), their organizations (%d) and public repository names (%d). No code, file paths, private repository names or e-mail addresses.",
			counts, len(id.People), len(id.Organizations), len(id.PublicRepositories))
	}
	return "Counts: " + counts + ", with people and private repositories under look-alike names only. No code, file paths, names or e-mail addresses."
}

func pl(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Send builds the next payload and sends it; on success the next one starts
// where this one ended.
func (s *signalsService) Send(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.on() {
		return s.skipLocked()
	}
	if s.link == nil {
		return errors.New("no link to Tomosu cloud")
	}
	s.fetchTeamSalt(ctx)
	p, last, err := s.Build()
	if err != nil {
		return err
	}
	if err := s.link.SendSignals(ctx, p, signalsSummary(p)); err != nil {
		if !errors.Is(err, cloudclient.ErrClosed) {
			s.store.Failed(err)
		}
		return err
	}
	return s.advance(last, p)
}

// skip is what happens instead of an upload while sharing is off: the
// cursor moves past every event so far, counted use is dropped, the runtime
// counts start again from now, and the history is marked as read, so
// nothing recorded while off is ever sent once sharing is on again. It sends
// nothing and needs no connection.
func (s *signalsService) skip() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.skipLocked()
}

// Switch makes a change to what may be sent (change saves it) and then
// drops everything recorded until then, the change's own audit events
// included, with no upload in between: turning sharing on sends nothing
// from while it was off, and turning it off keeps nothing for later.
func (s *signalsService) Switch(change func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := change(); err != nil {
		return err
	}
	return s.skipLocked()
}

func (s *signalsService) skipLocked() error {
	var last int64
	if s.evlog != nil {
		if es, err := s.evlog.Query(events.Filter{AfterID: s.store.Cursor().LastID}); err == nil {
			for _, e := range es {
				if e.ID > last {
					last = e.ID
				}
			}
		}
	}
	if s.runtime != nil {
		if t := s.runtime(); t != nil {
			_ = s.store.SetRuntimeBaseline(signals.RuntimeBaseline{Received: t.ItemsReceived, Accepted: t.ItemsAccepted, Dropped: t.ItemsDropped, Spans: t.Spans})
		}
	}
	if lc := s.store.Lifecycle(); !lc.Initialized {
		lc.Initialized = true
		_ = s.store.SetLifecycle(lc)
	}
	if st := s.store.IdentityState(); !st.Initialized {
		st.Initialized = true
		_ = s.store.SetIdentityState(st)
	}
	return s.store.Skip(last, time.Now())
}

// advance moves the cursor past a confirmed payload: the events and counters
// it carried are not sent again, and its engine version is remembered.
func (s *signalsService) advance(last int64, p signals.Payload) error {
	s.store.Sent(p.EngineVersion)
	// The calls it reported are not reported again; the ones made since
	// (this upload's own among them) go in the next one.
	cloudlink.Consume(p.CloudLink)
	if t := p.RuntimeTotals; t != nil {
		_ = s.store.SetRuntimeBaseline(signals.RuntimeBaseline{Received: t.ItemsReceived, Accepted: t.ItemsAccepted, Dropped: t.ItemsDropped, Spans: t.Spans})
	}
	return s.store.Advance(last, p.Until, sentCounters(p))
}

// sentCounters are the Store counters a payload carried, by their Store names.
func sentCounters(p signals.Payload) map[string]int {
	if p.UsageSnapshot != nil {
		// Exactly the counters the payload was built from.
		return p.UsageSnapshot
	}
	u := map[string]int{}
	for k, n := range p.Usage {
		u[k] += n
	}
	for k, n := range p.Surfaces.Commands {
		u["cmd."+k] += n
	}
	for k, n := range p.Errors {
		u["err."+k] += n
	}
	for page, steps := range p.Teasers {
		for step, n := range steps {
			u["teaser."+page+"."+step] += n
		}
	}
	return u
}

// fetchTeamSalt asks Tomosu cloud, once, for the team's secret behind the
// team keys of repositories, when someone is signed in and the engine does
// not have it yet. Time-boxed; without it uploads simply carry no team keys.
func (s *signalsService) fetchTeamSalt(ctx context.Context) {
	if s.link == nil || len(s.store.TeamSalt()) > 0 {
		return
	}
	if st := s.link.Status(); !st.SignedIn || st.Expired {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if b, err := s.link.TeamSalt(ctx); err == nil && len(b) >= 16 {
		_ = s.store.SetTeamSalt(b)
	}
}

// lifecycle brings the install's milestones up to date with these events and
// returns them for the payload. The first time, the whole operations log is
// read so an install that sent signals before keeps its real dates. While
// sharing is off (a preview: `signals show`, the Shared data page) nothing
// is kept, so no date from while it was off is ever sent.
func (s *signalsService) lifecycle(es []events.Event, signedIn bool) *signals.Lifecycle {
	st := s.store.Lifecycle()
	now := time.Now()
	if !st.Initialized && s.evlog != nil {
		if all, err := s.evlog.Query(events.Filter{}); err == nil {
			signals.Milestones(&st.Lifecycle, all, signedIn, now)
		}
		st.Initialized = true
	}
	signals.Milestones(&st.Lifecycle, es, signedIn, now)
	if s.on() {
		_ = s.store.SetLifecycle(st)
	}
	l := st.Lifecycle
	l.UpgradedFrom = signals.Upgraded(st.SentVersion, brand.Version)
	return &l
}

// errSignalsOff is an export asked for while the learning signals are off.
var errSignalsOff = errors.New("the learning signals are off")

// Export writes the next payload to dir (the outbox of an engine with no
// connection) and moves on as if it had been sent. While the learning
// signals are off it writes nothing and moves nothing (errSignalsOff).
func (s *signalsService) Export(dir string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.on() {
		return "", errSignalsOff
	}
	p, last, err := s.Build()
	if err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	// Private to the owner: with identity on, the payload names people.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := filepath.Join(dir, "signals-"+p.Until.UTC().Format("20060102T150405Z")+".json")
	tmp := name + ".part"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, name); err != nil {
		return "", err
	}
	if s.link != nil {
		cloudclient.OpenStore(s.dataDir).LogTransfer(cloudclient.Transfer{What: "Learning signals (outbox file)", Detail: signalsSummary(p)})
	}
	return name, s.advance(last, p)
}

// offSkipEvery is how often a running engine drops what was recorded while
// sharing is off (replaceable in tests).
var offSkipEvery = 30 * time.Second

// Run sends signals in the background: once after first, then every
// interval. Failures are recorded and retried next time; nothing waits on it.
// While sharing is off (any reason: Settings, `cloud off`, DO_NOT_TRACK),
// what is recorded is dropped at start and every offSkipEvery, so turning it
// on again, however that happens, sends nothing from before.
func (s *signalsService) Run(ctx context.Context, first, interval time.Duration, logf func(string, ...any)) {
	if !s.on() {
		_ = s.skip()
	}
	t := time.NewTimer(first)
	defer t.Stop()
	off := time.NewTicker(offSkipEvery)
	defer off.Stop()
	for {
		select {
		case <-ctx.Done():
			if !s.on() {
				_ = s.skip()
			}
			return
		case <-off.C:
			if !s.on() {
				_ = s.skip()
			}
			continue
		case <-t.C:
		}
		if err := s.Send(ctx); err != nil && !errors.Is(err, cloudclient.ErrClosed) && logf != nil {
			logf("learning signals not sent (they wait for the next try): %v", err)
		}
		t.Reset(interval)
	}
}

// Use counts a page or feature use (ui.Config.Usage).
func (s *signalsService) Use(name string) {
	if s.on() {
		s.store.Use(name)
	}
}

// Preview is the next payload, for the console (ui.SignalsSource).
func (s *signalsService) Preview() (any, ui.SignalsStatus, error) {
	p, _, err := s.Build()
	cur := s.store.Cursor()
	st := ui.SignalsStatus{On: s.on(), Sent: cur.Sent, LastSent: cur.LastSent, LastError: cur.LastErr, Open: s.link != nil && s.link.Open()}
	if !st.On {
		if why := cloudOff(s.cfg(), s.dataDir); why != "" {
			st.Why = brand.DisplayName + " cloud is off: " + why
		} else if doNotTrack() {
			st.Why = "DO_NOT_TRACK is set"
		}
	}
	if c := s.cfg(); c != nil && c.Cloud.SignalsInterval > 0 {
		st.Every = c.Cloud.SignalsInterval
	} else {
		st.Every = config.DefaultSignalsInterval
	}
	return p, st, err
}

// ciHost names the CI system the engine runs in (github, gitlab, bitbucket,
// other), or "" outside CI.
func ciHost() string {
	switch {
	case os.Getenv("GITHUB_ACTIONS") == "true":
		return "github"
	case os.Getenv("GITLAB_CI") != "":
		return "gitlab"
	case os.Getenv("BITBUCKET_BUILD_NUMBER") != "":
		return "bitbucket"
	case os.Getenv("CI") == "true" || os.Getenv("CI") == "1":
		return "other"
	}
	return ""
}

// countUse counts a command, an error or a teaser step for the learning
// signals (it stays on this machine until an upload carries it). Only when
// the data folder already exists, so a quick command never creates one.
func countUse(dataDir, name string) {
	if dataDir == "" {
		return
	}
	if st, err := os.Stat(dataDir); err != nil || !st.IsDir() {
		return
	}
	// Nothing is counted while sharing is off, so nothing recorded then is
	// sent once it is on again.
	if !signalsAllowed(quietConfig(""), dataDir) {
		return
	}
	st := signals.OpenStore(dataDir)
	st.Use(name)
	if strings.HasPrefix(name, "cmd.") {
		if login, host := scanActor(dataDir); login != "" {
			if c := signals.WhoCounter(host, login, name); c != "" {
				st.Use(c)
			}
		}
	}
}

// sendOnExit tries, once and briefly, to upload the learning signals at the
// end of a one-shot command (scan in a terminal or CI), so use outside
// `run` is not lost. It never delays the command by more than the time box
// and never changes its result; what is not sent waits for the next upload.
// <PREFIX>SIGNALS_ON_EXIT=0 turns it off (cloud.channels.signals: false
// turns all uploads off). With sharing off, this scan's events and counts
// are skipped so they are never sent later.
func sendOnExit(dataDir string, cfg *config.Config, src *ruleSource) {
	cfg = effectiveConfig(cfg)
	if !signalsAllowed(cfg, dataDir) {
		if st, err := os.Stat(dataDir); err == nil && st.IsDir() {
			_ = newSignals(dataDir, openEvents(dataDir, cfg), nil, func() *config.Config { return cfg }).skip()
		}
		return
	}
	if v := os.Getenv(brand.Env("SIGNALS_ON_EXIT")); v == "0" || strings.EqualFold(v, "false") {
		return
	}
	link := newCloudLink(cfg, dataDir, nil)
	if !link.Open() {
		return
	}
	s := newSignals(dataDir, openEvents(dataDir, cfg), link, func() *config.Config { return cfg })
	if !s.on() {
		return
	}
	if src != nil {
		ids := map[string]bool{}
		for _, c := range src.checks {
			ids[c.ID] = true
		}
		version := src.version
		s.known, s.rulesVersion = func(id string) bool { return ids[id] }, func() string { return version }
		s.ruleInfo = ruleInfoOf(src)
	}
	ctx, cancel := context.WithTimeout(context.Background(), signalsOnExitTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.Send(ctx)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// signalsOnExitTimeout bounds sendOnExit.
var signalsOnExitTimeout = 2 * time.Second

// runsIn says how the engine runs: kubernetes, docker or host.
func runsIn() string {
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return "kubernetes"
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "docker"
	}
	return "host"
}

// signalsCmd is `signals show|export`.
func signalsCmd(args []string, out, errw io.Writer) error {
	usage := usageError{fmt.Sprintf("usage: %[1]s signals show | %[1]s signals export --out DIR", brand.BinaryName)}
	if len(args) == 0 || (args[0] != "show" && args[0] != "export") {
		return usage
	}
	fs := flag.NewFlagSet("signals "+args[0], flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	rulesFlag := fs.String("rules", "", "rules directory or bundle (default: the installed or embedded rules)")
	outDir := fs.String("out", "", "the outbox folder to write the payload to (export)")
	if _, err := parseAnywhere(fs, args[1:]); err != nil {
		return err
	}
	if _, err := agentConfig(fs, *cf, io.Discard); err != nil { // applies the config's data_dir (loadConfig warns, once)
		return err
	}
	cfg, err := loadConfig(*cf, false, errw)
	if err != nil {
		return err
	}
	dataDir := ef.dir()
	link := newCloudLink(cfg, dataDir, nil)
	eff := effectiveConfig(cfg)
	s := newSignals(dataDir, openEvents(dataDir, cfg), link, func() *config.Config { return eff })
	if src, err := loadRules(*rulesFlag, ef, io.Discard); err == nil && src != nil {
		ids := map[string]bool{}
		for _, c := range src.checks {
			ids[c.ID] = true
		}
		version := src.version
		s.known, s.rulesVersion = func(id string) bool { return ids[id] }, func() string { return version }
		s.ruleInfo = ruleInfoOf(src)
	}
	if args[0] == "export" {
		if *outDir == "" {
			return usageError{"signals export needs --out DIR"}
		}
		if !s.on() {
			return fmt.Errorf("signals export: nothing written, because %s; an outbox file is meant to be sent, and nothing recorded while sharing is off is ever sent. `%s cloud status` shows what is on", signalsOffWhy(eff, dataDir), brand.BinaryName)
		}
		name, err := s.Export(*outDir)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote %s\n", name)
		return nil
	}
	p, _, err := s.Build()
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	fmt.Fprintln(out, string(b))
	if eff != nil && !config.On(eff.Cloud.MachineKey) {
		fmt.Fprintln(errw, "install_id is this install's random id (cloud.machine_key: false).")
	} else if _, src := cloudclient.SystemKey("x"); src == cloudclient.SystemKeyMachine {
		fmt.Fprintln(errw, "install_id is this computer's system key (a one-way hash of the operating system's machine id; cloud.machine_key: false uses the install's random id).")
	} else {
		fmt.Fprintln(errw, "install_id is this install's random id (no usable machine id here, e.g. a container or CI).")
	}
	if p.EngineID != "" {
		fmt.Fprintln(errw, "engine_id is this engine on this computer: a one-way hash of the system key and the folder it was started from (the folder is never sent).")
	}
	if !s.on() {
		fmt.Fprintf(errw, "Nothing is sent, because %s. This is what would be sent if it were on; what is recorded while it is off is never sent.\n", signalsOffWhy(eff, dataDir))
	}
	return nil
}

// signalsOffWhy says, in words, why the learning signals are off.
func signalsOffWhy(cfg *config.Config, dataDir string) string {
	switch {
	case cloudOff(cfg, dataDir) != "":
		return brand.DisplayName + " cloud is off (" + cloudOff(cfg, dataDir) + ")"
	case doNotTrack():
		return "DO_NOT_TRACK is set"
	}
	return "the learning signals are off (cloud.channels.signals: false)"
}

// signalsInterval is cloud.signals_interval, or its default.
func signalsInterval(cfg *config.Config) time.Duration {
	if cfg != nil && cfg.Cloud.SignalsInterval > 0 {
		return cfg.Cloud.SignalsInterval
	}
	return config.DefaultSignalsInterval
}

// findingFact reduces a finding to what the learning signals may carry: no
// title, file, line, code or evidence text.
func findingFact(it book.Item) signals.FindingFact {
	f := it.Finding
	ff := signals.FindingFact{Repo: f.Location.Repo, CheckID: f.CheckID, Category: f.Category, Severity: f.Severity,
		Origin: f.Origin.Label(), Route: finding.RouteOf(f).Key, Status: "open", CreatedAt: f.CreatedAt,
		Confidence: autofix.Score(f, autofix.History{}).Score}
	for _, e := range f.Evidence {
		if e.Service != "" {
			ff.Service = e.Service
			break
		}
	}
	if f.Fix != nil {
		ff.Fix = f.Fix.Kind
	}
	if it.Reaction != nil {
		switch it.Reaction.Reaction {
		case graph.ReactionAccepted:
			ff.Status = "accepted"
		case graph.ReactionRejected:
			ff.Status = "rejected"
		}
	}
	return ff
}

// ruleInfoOf gives a catalogue rule's name and version from loaded rules.
func ruleInfoOf(src *ruleSource) func(string) (string, int, bool) {
	type info struct {
		name    string
		version int
	}
	m := map[string]info{}
	for _, c := range src.checks {
		m[c.ID] = info{c.Name, c.Version}
	}
	return func(id string) (string, int, bool) {
		i, ok := m[id]
		return i.name, i.version, ok
	}
}

// scanActor is who ran a terminal or CI scan, and on which code host: the
// CI's user (GitHub Actions, GitLab CI), else the person signed in with
// `login github` on this machine; "" when nobody is known.
func scanActor(dataDir string) (login, host string) {
	switch ciHost() {
	case "github":
		return os.Getenv("GITHUB_ACTOR"), "github"
	case "gitlab":
		return os.Getenv("GITLAB_USER_LOGIN"), "gitlab"
	case "bitbucket", "other":
		return "", ""
	}
	if dataDir == "" {
		return "", ""
	}
	if st, err := os.Stat(dataDir); err != nil || !st.IsDir() {
		return "", ""
	}
	if l := ghapp.OpenStore(dataDir).Login(); l != nil {
		return l.User.Login, "github"
	}
	return "", ""
}
