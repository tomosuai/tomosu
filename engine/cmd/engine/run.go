// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// run: the runtime engine: OTLP receiver, context graph,
// code linking and the local UI.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/tomosuai/tomosu/engine/accesskeys"
	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/fixsafety"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/indexsync"
	"github.com/tomosuai/tomosu/engine/objstore"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tomosuai/tomosu/engine/agentbudget"
	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexpack"
	"github.com/tomosuai/tomosu/engine/ingest"
	"github.com/tomosuai/tomosu/engine/install"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/outcome"
	"github.com/tomosuai/tomosu/engine/rules"
	rt "github.com/tomosuai/tomosu/engine/runtime"
	"github.com/tomosuai/tomosu/engine/signals"
	"github.com/tomosuai/tomosu/engine/ui"
)

// Default listen addresses. Loopback by default; use
// --listen 0.0.0.0 in containers and Kubernetes.
const (
	defaultGRPCPort = "4317"
	defaultHTTPPort = "4318"
)

// warmUp is how long after start the engine reports that its windows are
// still filling.
const warmUp = 2 * time.Minute

// liveRules holds the current rules for the runtime evaluator.
type liveRules struct {
	p atomic.Pointer[ruleSource]
	// custom are the user's own rules (custom and proposed folders), added
	// to the shipped ones. Only active ones produce findings.
	custom atomic.Pointer[[]*rules.Check]
	// pro are the Pro rules of a Pro account, opened in memory from the
	// encrypted envelope (package prorules); nil without them.
	pro atomic.Pointer[proSet]
}

type proSet struct {
	checks  []*rules.Check
	version string
}

func (l *liveRules) set(s *ruleSource) { l.p.Store(s) }

// setPro puts the Pro rules in use, or takes them out (nil).
func (l *liveRules) setPro(cs []*rules.Check, version string) {
	if len(cs) == 0 {
		l.pro.Store(nil)
		return
	}
	l.pro.Store(&proSet{checks: cs, version: version})
}

// proChecks are the Pro rules in use.
func (l *liveRules) proChecks() []*rules.Check {
	if p := l.pro.Load(); p != nil {
		return p.checks
	}
	return nil
}

func (l *liveRules) setCustom(cs []*rules.Check) { l.custom.Store(&cs) }

func (l *liveRules) Current() ([]*rules.Check, string) {
	s := l.p.Load()
	if s == nil {
		return nil, ""
	}
	cp := l.custom.Load()
	pro := l.pro.Load()
	if (cp == nil || len(*cp) == 0) && pro == nil {
		return s.checks, s.version
	}
	seen := map[string]bool{}
	out := make([]*rules.Check, 0, len(s.checks))
	for _, c := range s.checks {
		seen[c.ID] = true
		out = append(out, c)
	}
	version := s.version
	if pro != nil {
		for _, c := range pro.checks {
			if !seen[c.ID] {
				seen[c.ID] = true
				out = append(out, c)
			}
		}
		version += "+pro:" + pro.version
	}
	if cp == nil || len(*cp) == 0 {
		return out, version
	}
	n := 0
	for _, c := range *cp {
		switch {
		case !seen[c.ID]:
			out = append(out, c)
			if c.Scored() {
				n++
			}
		case c.Overrides:
			// Your own rule marked overrides: true replaces the shipped or
			// Pro rule with the same id; without it the shipped one stays
			// and yours is ignored, so nothing changes silently (review R2).
			for i := range out {
				if out[i].ID == c.ID {
					out[i] = c
				}
			}
			if c.Scored() {
				n++
			}
		}
	}
	if n == 0 {
		return out, version
	}
	return out, fmt.Sprintf("%s+custom%d", version, n)
}

// Categories returns the loaded categories (the runtime investigation reads
// which pre-merge categories each runtime category investigates).
func (l *liveRules) Categories() []rules.Category {
	if s := l.p.Load(); s != nil {
		return s.categories
	}
	return nil
}

func (l *liveRules) from() string {
	if s := l.p.Load(); s != nil {
		return s.from
	}
	return ""
}

type runtimeView struct {
	eval    *rt.Evaluator
	rules   *liveRules
	store   *graph.Store
	code    *codestore.Store
	rcv     *ingest.Receiver
	writer  *graph.Writer
	started time.Time
	window  time.Duration
	puller  *indexsync.Puller // nil unless --index-source is set
	otlp    ui.OTLPInfo       // where the OTLP receiver listens
}

func (v *runtimeView) annotate(s *graph.ServiceSummary) {
	version := ""
	if n := len(s.Versions); n > 0 {
		version = s.Versions[n-1]
	}
	res := v.code.Resolve(s.Name, version)
	s.Code = graph.CodeStatus{Indexed: res.Entry != nil, Match: res.Match, Reason: res.Reason, ThirdParty: res.ThirdParty}
	if res.Entry != nil {
		s.Code.Repo, s.Code.Commit = res.Entry.Repo, res.Entry.Commit
	}
}

func (v *runtimeView) Services() ([]graph.ServiceSummary, error) {
	svcs, err := v.store.Services(v.window, time.Now())
	for i := range svcs {
		v.annotate(&svcs[i])
	}
	return svcs, err
}

func (v *runtimeView) Service(id int64) (*graph.ServiceDetail, error) {
	d, err := v.store.Service(id, v.window, time.Now())
	if d != nil {
		v.annotate(&d.Summary)
	}
	return d, err
}

func (v *runtimeView) Findings(status string, serviceID int64) ([]finding.Finding, error) {
	return v.eval.Findings(rt.Filter{Status: status, ServiceID: serviceID})
}

func (v *runtimeView) Status() ui.RuntimeStatus {
	is := v.rcv.Stats()
	cs := v.code.Summary()
	var dropped uint64
	for _, n := range is.Dropped {
		dropped += n
	}
	st := ui.RuntimeStatus{Mode: is.Mode, WarmingUp: time.Since(v.started) < warmUp, Uptime: time.Since(v.started).Round(time.Second).String(),
		Received: is.Spans + is.Logs + is.Points, Accepted: is.Accepted, Dropped: dropped, QueueFill: is.QueueFill,
		Indexes: len(cs.Indexes), IndexErrors: len(cs.Errors),
		Detail: v.detail(is, cs), Paused: is.Paused, DroppedPaused: is.Dropped[ingest.DropPaused]}
	_, st.RulesVersion = v.rules.Current()
	es := v.eval.Stats()
	st.ActiveFindings, st.Signals = es.Active, es.Checks
	if !is.LastReceived.IsZero() {
		st.LastReceived = time.Since(is.LastReceived).Round(time.Second).String() + " ago"
	}
	o := v.otlp
	o.Spans, o.Logs, o.Points = is.Spans, is.Logs, is.Points
	if svcs, err := v.Services(); err == nil {
		o.Services = len(svcs)
	}
	st.OTLP = &o
	return st
}

func (v *runtimeView) detail(is ingest.Stats, cs codestore.Summary) map[string]any {
	d := map[string]any{"ingest": is, "writer": v.writer.Stats(), "code_indexes": cs, "evaluation": v.eval.Stats()}
	if v.puller != nil {
		d["code_index_pull"] = v.puller.Last()
	}
	return d
}

type mapFlag map[string]string

func (m mapFlag) String() string { return fmt.Sprint(map[string]string(m)) }
func (m mapFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || k == "" || val == "" {
		return fmt.Errorf("want name=value, got %q", v)
	}
	m[k] = val
	return nil
}

func runEngine(args []string, out, errw io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runEngineCtx(ctx, args, out, errw)
}

// errRestart asks main to start the engine again in place (the console's
// Restart button), after a clean shutdown.
var errRestart = errors.New("restart requested")

// runEngineCtx runs until ctx ends (a signal in normal use, cancellation in
// tests), or until the console asks for a restart, when it returns
// errRestart after shutting down cleanly.
func runEngineCtx(ctx context.Context, args []string, out, errw io.Writer) error {
	ctx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	var restart atomic.Bool
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	listen := fs.String("listen", "127.0.0.1", "address the OTLP ports listen on (0.0.0.0 in containers)")
	grpcPort := fs.String("otlp-grpc-port", defaultGRPCPort, "OTLP/gRPC port (empty disables)")
	httpPort := fs.String("otlp-http-port", defaultHTTPPort, "OTLP/HTTP port (empty disables)")
	uiAddr := fs.String("ui", defaultUIAddr, "local UI address (empty disables)")
	openUI := fs.Bool("open", false, "open the console in this computer's browser, already unlocked")
	indexDir := fs.String("index-dir", "", "folder of code indexes (default <data-dir>/indexes)")
	var indexKeys listFlag
	fs.Var(&indexKeys, "index-key", "public key file that signs code index packages (repeatable)")
	indexSigned := fs.Bool("index-require-signed", false, "load only code index packages signed by an --index-key")
	indexSource := fs.String("index-source", "", "pull code index packages from this storage location into --index-dir: s3://, gs://, azblob:// or a folder (default $"+indexStoreEnv()+")")
	indexEvery := fs.Duration("index-pull-interval", time.Minute, "how often to look for new code index packages")
	indexKeep := fs.Int("index-keep", 20, "code index packages kept per repository when pulling (0 = all)")
	tokenFile := fs.String("ingest-token-file", "", "require collectors to send this bearer token")
	uiTokenFile := fs.String("ui-token-file", "", "fixed UI token for rule uploads (default: one-time token)")
	localConsole := fs.Bool("local-console", os.Getenv(brand.Env("LOCAL_CONSOLE")) == "true", "the console is reachable only from this computer (for example a container published on 127.0.0.1): your browser reads without signing in; first-time setup uses the printed unlock link (env "+brand.Env("LOCAL_CONSOLE")+")")
	sample := fs.Int("sample", 20, "keep 1 in N ordinary traces in detail (errors and slow traces are always kept)")
	queue := fs.Int("queue", 2048, "ingest queue size, in batches")
	sourceLimit := fs.Float64("source-limit", 0, "max ordinary items per second per source (0 = unlimited)")
	detailTTL := fs.Duration("retain-detail", 24*time.Hour, "how long kept spans are stored")
	aggTTL := fs.Duration("retain-aggregates", 7*24*time.Hour, "how long per-minute aggregates are stored")
	window := fs.Duration("window", 15*time.Minute, "window the UI summarizes")
	rulesFlag := fs.String("rules", "", "rules directory or signed bundle (default: installed bundle, then the embedded snapshot)")
	evalEvery := fs.Duration("eval-interval", time.Minute, "how often runtime signals are evaluated")
	evalWindow := fs.Duration("eval-window", 5*time.Minute, "the recent window runtime signals judge")
	evalBaseline := fs.Duration("eval-baseline", time.Hour, "the window before it, used for comparison")
	maps := mapFlag{}
	fs.Var(maps, "map", "assign a service to a repository: service=repo (repeatable)")
	sources := mapFlag{}
	fs.Var(sources, "source", "a local folder holding a repository's code at the indexed commit, so drop-in fixes can be written: repo=dir (repeatable)")
	cf := configFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := config.ApplyEnvFlags(fs); err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	// A config file is optional here, and a stale one found by default only
	// warns, so it can never stop a running engine from starting.
	cfg, err := loadConfig(*cf, false, errw)
	if err != nil {
		return err
	}
	if cfg != nil {
		if err := config.Overlay(fs, cfg.File, cfg.RunSettings()); err != nil {
			return codeError{code: exitScanError, msg: err.Error()}
		}
		indexpack.SetMaxBytes(int64(cfg.Run.IndexMaxMB) << 20) // 0: the default
	}
	dataDir := ef.dir()
	if *indexDir == "" {
		*indexDir = filepath.Join(dataDir, "indexes")
	}
	readToken := func(p string) (string, error) {
		if p == "" {
			return "", nil
		}
		b, err := os.ReadFile(p)
		return strings.TrimSpace(string(b)), err
	}
	ingestToken, err := readToken(*tokenFile)
	if err != nil {
		return err
	}
	if ingestToken == "" {
		ingestToken = os.Getenv(brand.Env("INGEST_TOKEN"))
	}

	store, err := graph.Open(filepath.Join(dataDir, "graph", "graph.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	evlog := openEvents(dataDir, cfg)
	if evlog != nil {
		defer evlog.Close()
	}
	addEvents := func(es ...events.Event) {
		if evlog != nil {
			_ = evlog.Add(es...)
		}
	}
	code := codestore.Open(*indexDir, maps)
	verify, err := indexVerify(indexKeys, *indexSigned)
	if err != nil {
		return err
	}
	code.SetVerify(verify)
	// Indexes in the customer's bucket are pulled into the index folder;
	// the folder stays the one place the engine reads from.
	var puller *indexsync.Puller
	// Where: the storage chosen in Settings (run.index_store) when there is one, so what is saved in the console is what
	// runs; otherwise --index-source, then $TOMOSU_INDEX_STORE (CI and containers that have no Settings).
	var runCfg config.Run
	if cfg != nil {
		runCfg = cfg.Run
	}
	if src := firstNonEmpty(runCfg.IndexLocation(), *indexSource, os.Getenv(indexStoreEnv())); src != "" {
		ist, err := objstore.Open(src, runCfg.IndexEnv(os.Getenv))
		if err != nil {
			return fmt.Errorf("code index storage %s: %w", redactLocation(src), err)
		}
		puller = indexsync.NewPuller(ist, indexsync.PullOptions{Dir: *indexDir, Verify: verify, Keep: *indexKeep})
		report := func(r indexsync.PullResult) {
			if r.Error != "" {
				fmt.Fprintf(errw, "warning: code indexes from %s: %s\n", r.Store, r.Error)
			}
			addEvents(events.Event{Kind: events.KindIndexPull, Source: "run", Detail: r.Store, Count: len(r.Downloaded), Label: map[bool]string{true: "error", false: "ok"}[r.Error != ""]})
			if len(r.Downloaded) > 0 || len(r.Removed) > 0 {
				_ = code.Reload()
			}
		}
		pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Second)
		report(puller.Pull(pctx))
		pcancel()
		bg, bgStop := context.WithCancel(context.Background())
		defer bgStop()
		go func() {
			select {
			case <-bg.Done():
				return
			case <-time.After(*indexEvery):
			}
			puller.Run(bg, *indexEvery, report)
		}()
	}
	// Loading indexes from the data folder is the common case — most
	// installs have no bucket to pull from — and it was never recorded, so
	// the dashboard's code-index chart was empty on every install that did
	// not use --index-source. Record a load whenever the set changes.
	indexFingerprint := ""
	noteIndexes := func() {
		cs := code.Summary()
		var b strings.Builder
		for _, ix := range cs.Indexes {
			fmt.Fprintf(&b, "%s@%s/%d;", ix.Repo, ix.Commit, ix.Files)
		}
		if b.String() == indexFingerprint {
			return
		}
		first := indexFingerprint == ""
		indexFingerprint = b.String()
		what := "reloaded"
		if first {
			what = "loaded"
		}
		addEvents(events.Event{Kind: events.KindIndexPull, Source: "run", Label: "ok", Detail: cs.Dir,
			Count: len(cs.Indexes), Data: map[string]any{"how": "loaded", "what": what}})
	}
	if err := code.Reload(); err != nil {
		fmt.Fprintf(errw, "warning: code indexes: %v\n", err)
	}
	noteIndexes()
	rcv := ingest.New(ingest.Config{QueueBatches: *queue, Token: ingestToken, SourceItemsPerSec: *sourceLimit})
	writer := graph.NewWriter(store, code, graph.WriterConfig{SampleOneIn: *sample})

	var wg sync.WaitGroup
	go rcv.WatchMemory(ctx, time.Second)
	stopWatch := make(chan struct{})
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stopWatch:
				return
			case <-t.C:
				_ = code.Reload()
				noteIndexes()
			}
		}
	}()
	defer close(stopWatch)
	wctx, wcancel := context.WithCancel(context.Background())
	defer wcancel()
	wg.Add(1)
	go func() { defer wg.Done(); writer.Run(wctx, rcv, 5*time.Second) }()
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := store.Prune(time.Now(), *detailTTL, *aggTTL); err != nil {
					fmt.Fprintln(errw, "prune:", err)
				}
				// The operations log and the agent memory age out here too
				// (events_days, llm.memory_days); reads already hid expired
				// rows, but nothing deleted them.
				if ev := openEvents(dataDir, cfg); ev != nil {
					if err := ev.Prune(); err != nil {
						fmt.Fprintln(errw, "prune events:", err)
					}
					ev.Close()
				}
				memDays := 0 // agentmem.DefaultDays
				if cfg != nil {
					memDays = cfg.LLM.MemoryDays
				}
				if err := agentmem.Open(dataDir, memDays).Prune(); err != nil {
					fmt.Fprintln(errw, "prune agent memory:", err)
				}
			}
		}
	}()

	var servers []*http.Server
	serve := func(name, addr string, h http.Handler) error {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("%s on %s: %w", name, addr, err)
		}
		srv := ingest.Server(h)
		servers = append(servers, srv)
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintf(errw, "%s: %v\n", name, err)
			}
		}()
		fmt.Fprintf(out, "%-10s %s\n", name, ln.Addr())
		return nil
	}
	fmt.Fprintf(out, "%s engine %s\n", brand.DisplayName, brand.Version)
	if *grpcPort != "" {
		if err := serve("OTLP/gRPC", net.JoinHostPort(*listen, *grpcPort), rcv.GRPCHandler()); err != nil {
			return err
		}
	}
	if *httpPort != "" {
		if err := serve("OTLP/HTTP", net.JoinHostPort(*listen, *httpPort), rcv.HTTPHandler()); err != nil {
			return err
		}
	}
	// Rules: loaded like scan does, and swapped without a restart when a new
	// bundle is installed (UI upload, rules import, inbox watcher).
	live := &liveRules{}
	src, err := loadRules(*rulesFlag, ef, errw)
	if err != nil {
		fmt.Fprintf(errw, "warning: %v; runtime signals are off until rules are installed\n", err)
		src = &ruleSource{version: "none"}
	}
	live.set(src)
	var inst *install.Installer
	if kr, err := ef.keyring(); err == nil {
		inst, _ = install.New(install.Config{DataDir: dataDir, Keyring: kr,
			LicenseID: firstNonEmpty(*ef.licenseID, os.Getenv(brand.Env("LICENSE_ID"))),
			OnInstall: func(b *bundle.Bundle) {
				live.set(fromBundle(b, "installed bundle"))
				addEvents(events.Event{Kind: events.KindRuleChange, Source: "run", Label: "bundle installed", Detail: b.Manifest.Version})
			}})
	}
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return err
	}
	evaluator := rt.New(store, ev, live, rt.Config{Interval: *evalEvery, Recent: *evalWindow, Baseline: *evalBaseline,
		Unlinked: func(service, version string) string { return unlinkedReason(code, service, version) }})
	go evaluator.Run(ctx)

	view := &runtimeView{store: store, code: code, rcv: rcv, writer: writer, started: time.Now(), window: *window, eval: evaluator, rules: live, puller: puller,
		otlp: ui.OTLPInfo{Listen: *listen, GRPCPort: *grpcPort, HTTPPort: *httpPort, TokenRequired: ingestToken != ""}}
	branchScans := ghscan.OpenStore(dataDir)
	bookCfg := book.Config{Code: code, Rules: live, Eval: ev, Store: store, Sources: sources, Branches: func() []finding.Finding { return reweighAgent(branchScans.Findings(), live) },
		Runtime: func(status string) ([]finding.Finding, error) { return evaluator.Findings(rt.Filter{Status: status}) },
		// A page asks for the list several times; building it walks every index
		// and signal, so reuse it for a few seconds.
		ListCache: 5 * time.Second}
	// con is the console, set further down; the agent hooks below read the
	// settings as they are now through it (liveCfg), so the schedule and the
	// daily budget apply without a restart.
	var con *console
	liveCfg := func() *config.Config {
		if con != nil {
			return con.current()
		}
		return cfg
	}
	daily := agentbudget.Open(dataDir)
	liveLimits := func() agentbudget.Limits {
		c := liveCfg()
		if c == nil {
			return agentbudget.Limits{}
		}
		return agentbudget.Limits{Calls: c.LLM.DailyCalls(), Tokens: c.LLM.MaxDailyTokens}
	}
	// run.ingest: pausing and resuming applies within seconds, with no
	// restart. Paused data is dropped as it arrives and counted; the
	// sender is never slowed.
	applyIngest := func() {
		c := liveCfg()
		p := c != nil && c.Run.IngestPaused()
		if p != rcv.Paused() {
			rcv.SetPaused(p)
			fmt.Fprintf(errw, "note: taking in OpenTelemetry data is %s (run.ingest)\n", map[bool]string{true: "paused", false: "resumed"}[p])
		}
	}
	applyIngest()
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				applyIngest()
			}
		}
	}()
	// The agent's schedule and daily budget, as they are now.
	bookCfg.AgentGate = func() book.AgentGate {
		c := liveCfg()
		if c == nil {
			return book.AgentGate{Mode: book.GateContinuous}
		}
		sch := c.LLM.RuntimeSchedule()
		st := daily.Status(liveLimits())
		return book.AgentGate{Mode: sch.Mode, Every: sch.Every, Label: sch.String(), MinSeverity: c.LLM.MinSeverity(),
			Signals: c.LLM.RuntimeSignals, BudgetOut: st.Exhausted, ResumeAt: st.ResumeAt}
	}
	var mem *agentmem.Memory
	if cfg != nil && cfg.LLM.Enabled {
		mem = agentmem.Open(dataDir, cfg.LLM.MemoryDays)
		if config.On(cfg.LLM.Runtime) {
			// Model assist on the running engine's findings, in the
			// background, for repositories given a source folder.
			bookCfg.Assist = func(actx context.Context, e *codestore.Entry, root string, fs []finding.Finding) []finding.Finding {
				src := live.p.Load()
				if src == nil {
					return nil
				}
				checks := map[string]*rules.Check{}
				for _, c := range src.checks {
					checks[c.ID] = c
				}
				st := &llmStage{cfg: cfg, src: src, ev: ev, checks: checks, idx: e.Index, root: root, errw: errw, mode: "run", mem: mem, daily: daily, limits: liveLimits}
				out := st.apply(actx, len(fs), fs)
				if sum := st.Summary(); sum != nil {
					fmt.Fprintf(errw, "%s: %s\n", e.Repo, sum.Line())
					addEvents(modelRunEvent(e.Repo, "run", sum))
				}
				return out
			}
			// Rule findings production points at with no drop-in fix: the
			// agent drafts one first, with the production evidence.
			bookCfg.DataDir = dataDir
			if config.On(cfg.LLM.Draft) {
				bookCfg.Draft = func(actx context.Context, e *codestore.Entry, root string, fs []finding.Finding) []finding.Finding {
					src := live.p.Load()
					if src == nil {
						return nil
					}
					checks := map[string]*rules.Check{}
					for _, c := range src.checks {
						checks[c.ID] = c
					}
					st := &llmStage{cfg: cfg, src: src, ev: ev, checks: checks, idx: e.Index, root: root, errw: errw, mode: "run", mem: mem, daily: daily, limits: liveLimits}
					out := st.applyRuntimeDrafts(actx, fs)
					if sum := st.Summary(); sum != nil {
						fmt.Fprintf(errw, "%s: runtime drafts: %s\n", e.Repo, sum.Line())
						addEvents(modelRunEvent(e.Repo, "run", sum))
					}
					return out
				}
			} else {
				bookCfg.AgentOff = "llm.draft is off (Settings → " + finding.Agent() + ")"
			}
			// Production signals no rule explains: the agent reads the
			// investigation's suspects with the evidence.
			if !config.On(cfg.LLM.Review) {
				bookCfg.AgentOff = "llm.review is off (Settings → " + finding.Agent() + ")"
			} else {
				bookCfg.Investigate = func(actx context.Context, e *codestore.Entry, root string, r finding.Finding) []finding.Finding {
					src := live.p.Load()
					if src == nil {
						return nil
					}
					checks := map[string]*rules.Check{}
					for _, c := range src.checks {
						checks[c.ID] = c
					}
					st := &llmStage{cfg: cfg, src: src, ev: ev, checks: checks, idx: e.Index, root: root, errw: errw, mode: "run", mem: mem, daily: daily, limits: liveLimits}
					found := st.applyRuntime(actx, r)
					if sum := st.Summary(); sum != nil {
						fmt.Fprintf(errw, "%s: %s: %s\n", e.Repo, r.CheckID, sum.Line())
						addEvents(modelRunEvent(e.Repo, "run", sum))
					}
					return found
				}
			}
			fmt.Fprintf(out, "model      %s (runtime assist for repositories with --source)\n", cfg.ModelsConfig().Name())
		} else {
			bookCfg.AgentOff = "llm.runtime is off (Settings → " + finding.Agent() + ")"
		}
	} else {
		bookCfg.AgentOff = "model assist is off (Settings → " + finding.Agent() + ")"
	}
	// Set below, before the console starts taking Accepts.
	var cloud *cloudclient.Link
	bookCfg.OnReaction = func(it *book.Item, r graph.Reaction) {
		addEvents(reactionEvent(r, &it.Finding, "ui"))
		// An Accept counts as fixed in the PRI at once (and a Reject changes
		// nothing to fix): send it now rather than at the next tick.
		if cloud != nil {
			cloud.Trigger()
		}
	}
	if evlog != nil {
		var rs []agentmem.Reaction
		if m, err := store.LatestReactions(); err == nil {
			for _, r := range m {
				rs = append(rs, agentmem.Reaction{FindingID: r.FindingID, CheckID: r.CheckID, Reaction: r.Reaction, Reason: r.Reason, At: r.At})
			}
		}
		var mem []agentmem.Entry
		if cfg != nil {
			mem, _ = agentmem.Open(dataDir, cfg.LLM.MemoryDays).Load()
		}
		seedEvents(evlog, rs, mem)
	}
	recs := book.New(bookCfg)
	go func() {
		// Pre-merge checks re-run when an index or the rules change.
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		var lastSnap time.Time
		lastKey := ""
		for {
			if err := recs.Refresh(ctx); err != nil && ctx.Err() == nil {
				fmt.Fprintln(errw, "warning:", err)
			}
			// The dashboard's open-findings and signals lines: a snapshot when
			// something changed, and at least every 30 minutes.
			if items, err := recs.List(ctx, book.Filter{View: "open"}); err == nil && evlog != nil {
				snap, key := findingsSnapshots(items)
				active, _ := evaluator.Findings(rt.Filter{Status: "active"})
				bySignal := map[string]any{}
				for _, f := range active {
					n, _ := bySignal[f.CheckID].(float64)
					bySignal[f.CheckID] = n + 1
				}
				key += fmt.Sprintf("|signals=%d|%v", len(active), bySignal)
				if key != lastKey || time.Since(lastSnap) > 30*time.Minute {
					// Which runtime signals are firing, by id, for the
					// learning signals' runtime section.
					var data map[string]any
					if len(bySignal) > 0 {
						data = map[string]any{"by_signal": bySignal}
					}
					addEvents(append(snap, events.Event{Kind: events.KindSignals, Source: "run", Count: len(active), Data: data})...)
					lastKey, lastSnap = key, time.Now()
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	cfgFile := ""
	if cfg != nil && cfg.File != "(environment)" {
		cfgFile = cfg.File
	} else {
		cfgFile = firstNonEmpty(*cf, os.Getenv(brand.Env("CONFIG")))
	}
	con = &console{cfgFile: cfgFile, dataDir: dataDir, evlog: evlog, live: live, eval: ev, code: code, recs: recs, store: store, puller: puller, view: view, indexDir: *indexDir}
	con.reloadCustom()
	// The link to Tomosu cloud: idle until someone signs up from the PRI card,
	// and never in the way of findings (every call is time-boxed and any
	// failure is only recorded for the console).
	cloud = newCloudLinkLive(cfg, con.current, dataDir, &priCollector{recs: recs, view: view, code: code, ev: ev, branches: branchScans, prs: fixpr.OpenStore(dataDir)})
	go cloud.Run(ctx, 45*time.Second, func(f string, a ...any) { fmt.Fprintf(errw, "warning: "+f+"\n", a...) })
	// Pro rules: for a Pro account, fetched encrypted to this install, opened
	// in memory only, and kept working offline until they expire.
	pro := newProRules(cfg, ef, dataDir, cloud, live)
	con.pro = pro
	models.OnFirstProPrompt(func() { fmt.Fprintln(errw, "note: model calls use the Pro prompts (encrypted, not shown)") })
	if err := pro.Load(); err != nil {
		fmt.Fprintf(errw, "warning: pro rules: %v\n", err)
	}
	go pro.Run(ctx, 30*time.Second, proInterval(cfg), func(f string, a ...any) { fmt.Fprintf(errw, "warning: "+f+"\n", a...) })
	// Learning signals: counts of how rules, fixes, the agent and the
	// product fare, and, with identity on, who uses the engine; sent every
	// hour with no sign-in (never code or paths; `signals show`). Never in
	// the way of findings.
	sig := newSignals(dataDir, evlog, cloud, con.current)
	con.signals = sig
	sig.known = func(id string) bool {
		if src := live.p.Load(); src != nil {
			for _, c := range src.checks {
				if c.ID == id {
					return true
				}
			}
		}
		for _, c := range live.proChecks() {
			if c.ID == id {
				return true
			}
		}
		return false
	}
	sig.ruleInfo = func(id string) (string, int, bool) {
		if src := live.p.Load(); src != nil {
			for _, c := range src.checks {
				if c.ID == id {
					return c.Name, c.Version, true
				}
			}
		}
		for _, c := range live.proChecks() {
			if c.ID == id {
				return c.Name, c.Version, true
			}
		}
		return "", 0, false
	}
	sig.rulesVersion = func() string { _, v := live.Current(); return v }
	sig.health = con.Health
	sig.findings = func() []signals.FindingFact {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out []signals.FindingFact
		for _, v := range []string{"open", "rejected"} {
			items, err := recs.List(ctx, book.Filter{View: v})
			if err != nil {
				continue
			}
			for _, it := range items {
				out = append(out, findingFact(it))
			}
		}
		return out
	}
	sig.runtime = func() *signals.RuntimeStats {
		st := view.Status()
		r := &signals.RuntimeStats{ItemsReceived: st.Received, ItemsAccepted: st.Accepted, ItemsDropped: st.Dropped, Mode: st.Mode,
			CodeIndexes: st.Indexes, ActiveSignals: st.Signals, ActiveFindings: st.ActiveFindings}
		if st.OTLP != nil {
			r.Spans = st.OTLP.Spans
		}
		if svcs, err := view.Services(); err == nil {
			r.Services = len(svcs)
		}
		return r
	}
	sig.rules = func() *signals.RulesStats {
		checks, _ := live.Current()
		r := &signals.RulesStats{Pro: len(live.proChecks()), ByTier: map[string]int{}, ByStatus: map[string]int{}, ByKind: map[string]int{}, ByCategory: map[string]int{}}
		if cp := live.custom.Load(); cp != nil {
			r.Custom = len(*cp)
		}
		for _, c := range checks {
			r.Total++
			r.ByTier[string(c.Tier)]++
			r.ByStatus[string(c.Status)]++
			r.ByKind[string(c.Kind)]++
			r.ByCategory[c.Category]++
		}
		return r
	}
	signalsGraph := &graphSource{code: code, view: view, recs: recs, ttl: 5 * time.Minute, areasFile: filepath.Join(dataDir, "areas.yaml")}
	sig.graph = func() *signals.GraphStats {
		g := signalsGraph.Graph()
		if g == nil {
			return nil
		}
		out := &signals.GraphStats{Nodes: map[string]int{}, Edges: map[string]int{}, Repos: len(g.Repos), MoreRepos: len(g.MoreRepos), LockedLayers: len(g.Locked)}
		for _, n := range g.Nodes {
			out.Nodes[n.Type]++
		}
		for _, e := range g.Edges {
			out.Edges[e.Type]++
		}
		return out
	}
	sig.integrations = func() signals.Integrations {
		st := view.Status()
		i := signals.Integrations{OTelReceiving: st.Received > 0, LoadMode: st.Mode, Drops: signals.DropsBucket(st.Dropped),
			CodeIndexes: st.Indexes, CodeHosts: map[string]bool{"github": ghapp.OpenStore(dataDir).App() != nil}}
		fs := forge.OpenStore(dataDir)
		i.CodeHosts["gitlab"], i.CodeHosts["bitbucket"] = fs.App(forge.GitLab) != nil, fs.App(forge.Bitbucket) != nil
		if c := con.current(); c != nil {
			i.ModelEnabled = c.LLM.Enabled
		}
		ps := pro.Status()
		switch {
		case ps.Active:
			i.ProRules, i.ProExpiresIn = "active", signals.ExpiresInBucket(time.Until(ps.ExpiresAt))
		case !ps.ExpiresAt.IsZero() && time.Now().After(ps.ExpiresAt):
			i.ProRules = "expired"
		case ps.Entitled:
			i.ProRules = "none"
		default:
			i.ProRules = "not-entitled"
		}
		return i
	}
	go sig.Run(ctx, 2*time.Minute, signalsInterval(cfg), func(f string, a ...any) { fmt.Fprintf(errw, "warning: "+f+"\n", a...) })
	if *uiAddr != "" {
		econf := cfg // the engine's configuration; cfg below is the console's
		cfg := ui.Config{Runtime: view, Installer: inst, Recs: recs, Console: con, PRI: cloud, ProRules: proView{m: pro, readable: econfAllowsReadable(econf)},
			Signals: sig, Usage: sig.Use}
		if mem != nil {
			cfg.Agent = agentView{mem: mem, store: store}
		}
		tok, err := readToken(*uiTokenFile)
		if err != nil {
			return err
		}
		oneTime := tok == ""
		con.tokenSet = !oneTime || os.Getenv(brand.Env("UI_TOKEN")) != ""
		if oneTime {
			tok = firstNonEmpty(os.Getenv(brand.Env("UI_TOKEN")), ui.NewToken())
		}
		cfg.Token = tok
		cfg.Keys = accesskeys.Open(dataDir)
		cfg.LocalConsole = *localConsole
		cfg.ReadAccess = func() string { return con.current().Run.ConsoleRead }
		cfg.ConsoleHosts = func() []string { return con.current().Run.ConsoleHosts }
		cfg.GitHub = con.github()
		// GitLab and Bitbucket on Connect: the customer's own OAuth application.
		cfg.Forges = forge.OpenStore(con.dataDir)
		cfg.OnForgeSignIn = func(host string, u forge.User, groups []string) {
			if !identityAllowed(con.current(), con.dataDir) {
				return
			}
			st := signals.OpenStore(con.dataDir)
			st.SignedIn(signals.Person{Login: u.Login, Name: u.Name, Host: host, UserID: u.ID})
			st.AddOrgs(host, groups)
		}
		prs := &fixPRService{store: fixpr.OpenStore(dataDir), gh: ghapp.OpenStore(dataDir), recs: recs, eval: ev, rules: live.Current, evlog: evlog, changed: cloud.Trigger,
			failed: func() { sig.Use("err.pr_open_failed") }}
		// The Pro CI/CD check before a pull request opens: its settings are
		// read at each use, so Settings takes effect without a restart.
		prs.gate = newCIGate(func() (config.CIGate, models.Config) {
			c := con.current()
			if c == nil {
				return config.CIGate{}, models.Config{}
			}
			return c.CIGate, c.ModelsConfig()
		}, func() bool { return cloud != nil && cloud.ProEntitled() })
		cfg.FixPRs = prs
		memDays := agentmem.DefaultDays
		if c := con.current(); c != nil && c.LLM.MemoryDays > 0 {
			memDays = c.LLM.MemoryDays
		}
		memStore := agentmem.Open(dataDir, memDays)
		cfg.Memory = memoryView{mem: memStore}
		cfg.Purge = purgeView{dataDir: dataDir}
		// A merged fix's code is in the repository: the agent memory keeps
		// only its verdict and words. Merges recorded before this version
		// are trimmed once at start.
		prs.merged = func(ids map[string]bool) { _, _ = memStore.TrimCode(ids) }
		if rs, err := prs.store.List(); err == nil {
			prs.noteMerged(rs)
		}
		cfg.Audit = auditView{code: code, recs: recs, evlog: evlog, prs: prs.store}
		go prs.watch(ctx, 5*time.Minute)
		fixes := newFixTracker(dataDir, prs.store, recs, code, view)
		cfg.Fixes = fixes
		sig.outcomes = func() (int, int) { c := outcome.Count(fixes.All()); return c.Kept, c.Reverted }
		sig.outcomesByCheck = func() (map[string]int, map[string]int) {
			kept, reverted := map[string]int{}, map[string]int{}
			for _, t := range fixes.All() {
				switch t.Stage {
				case outcome.StageKept:
					kept[t.CheckID]++
				case outcome.StageReverted:
					reverted[t.CheckID]++
				}
			}
			return kept, reverted
		}
		go watchFixes(ctx, fixes, 5*time.Minute)
		// Fix safety's paid steps: only
		// with a Tomosu cloud sign-in whose plan includes them.
		if cloud != nil {
			fsvc := &fixSafetyService{store: fixsafety.OpenStore(dataDir), tracker: fixes, link: cloud, graph: store, recs: recs, prs: prs.store,
				gh: ghapp.OpenStore(dataDir), cfg: con.current, now: time.Now, evlog: evlog, known: sig.known,
				logf: func(format string, a ...any) { fmt.Fprintf(errw, "warning: "+format+"\n", a...) }}
			if *uiAddr != "" {
				fsvc.console = consoleURL(*uiAddr)
			}
			cfg.FixSafety = fsvc
			go fsvc.run(ctx, 10*time.Minute)
		}
		cfg.Graph = &graphSource{code: code, view: view, recs: recs, prs: prs.store, ttl: 10 * time.Second, areasFile: filepath.Join(dataDir, "areas.yaml")}
		cfg.UnlockCode = ui.NewUnlockCode()
		cfg.Restart = func() {
			restart.Store(true)
			cancelRun()
		}
		bs := branchScanner{store: branchScans, gh: ghapp.OpenStore(dataDir), eval: ev, rules: live.Current, evlog: evlog, running: newRunningScans(), changed: cloud.Trigger,
			cleanup: scanCleanup{reactions: store, mem: agentmem.Open(dataDir, memDays), prs: prs.store, pri: cloud, recs: recs}}
		if econf != nil && econf.LLM.Enabled {
			bs.modelName = econf.ModelsConfig().Name()
			// Model assist over a branch scan, asked for per scan on the
			// scan page: the same three cases as `scan` and `run`, under
			// the same per-run budget.
			bs.assist = func(actx context.Context, idx *indexer.Index, root string, arch *archmap.Map, fs []finding.Finding) ([]finding.Finding, string) {
				src := live.p.Load()
				if src == nil {
					return fs, "the rules were not loaded, so the model was not asked"
				}
				checks := map[string]*rules.Check{}
				for _, c := range src.checks {
					checks[c.ID] = c
				}
				st := &llmStage{cfg: econf, src: src, ev: ev, checks: checks, idx: idx, root: root, errw: errw, mode: "scan", mem: mem, daily: daily, limits: liveLimits, arch: arch}
				out := st.apply(actx, len(fs), fs)
				if arch != nil {
					arch.Claims = st.claims
				}
				line := "model assist was asked for but did not run"
				if sum := st.Summary(); sum != nil {
					line = sum.Line()
					fmt.Fprintf(errw, "%s: %s\n", idx.Repo, line)
					addEvents(modelRunEvent(idx.Repo, "scan", sum))
				}
				return out, line
			}
		}
		cfg.Branches = bs
		// Auto Fix on the Findings page: Tomosu Agent reviews the plan with
		// the customer's own model while model assist is on (read each time,
		// so turning it on in Settings takes effect at once).
		cfg.AutoFixModel = func() (models.Config, bool) {
			c := con.current()
			if c == nil || !c.LLM.Enabled {
				return models.Config{}, false
			}
			mc := c.ModelsConfig()
			return mc, mc.Validate() == nil
		}
		cfg.Names = func() (map[string]string, map[string]string) {
			cats, checks := map[string]string{}, map[string]string{}
			if src := live.p.Load(); src != nil {
				for _, c := range src.categories {
					cats[c.ID] = c.Name
				}
			}
			all, _ := live.Current()
			for _, c := range all {
				if c.Name != "" {
					checks[c.ID] = c.Name
				}
			}
			return cats, checks
		}
		h, err := ui.Handler(cfg)
		if err != nil {
			return err
		}
		if err := serve("UI", *uiAddr, h); err != nil {
			return err
		}
		if oneTime && os.Getenv(brand.Env("UI_TOKEN")) == "" {
			fmt.Fprintf(out, "UI token for accept/reject and rule uploads (valid while this process runs): %s\n", tok)
		}
		link := consoleURL(*uiAddr) + "/unlock/" + cfg.UnlockCode
		fmt.Fprintf(out, "console    %s\nunlock     %s  (opens the console ready to make changes; one use, %d minutes)\n", consoleURL(*uiAddr), link, int(ui.UnlockTTL.Minutes()))
		if *openUI {
			browserOpener(link)
		}
	}
	_, rv := live.Current()
	fmt.Fprintf(out, "rules      %s (%s)\n", rv, live.from())
	cs := code.Summary()
	fmt.Fprintf(out, "data       %s\nindexes    %s (%d loaded", dataDir, *indexDir, len(cs.Indexes))
	if len(cs.Errors) > 0 {
		fmt.Fprintf(out, ", %d unreadable", len(cs.Errors))
	}
	fmt.Fprintln(out, ")")
	if ingestToken == "" && *listen != "127.0.0.1" && *listen != "localhost" {
		fmt.Fprintln(errw, "warning: OTLP ports accept data from anyone who can reach them; restrict them with a network policy or --ingest-token-file")
	}

	<-ctx.Done()
	if restart.Load() {
		fmt.Fprintln(out, "restarting (asked for in the console)")
	} else {
		fmt.Fprintln(out, "shutting down")
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(sctx)
	}
	wcancel()
	wg.Wait() // the writer flushes what it holds before exiting
	if restart.Load() {
		return errRestart
	}
	return nil
}

// agentView gives the UI the agent's recent work and digest.
type agentView struct {
	mem   *agentmem.Memory
	store *graph.Store
}

func (a agentView) Recent(n int) []agentmem.Entry {
	es, _ := a.mem.Load()
	return agentmem.NewIndex(es).Recent(n, agentmem.KindFinding, agentmem.KindSuggestion, agentmem.KindRun)
}

func (a agentView) Digest(since time.Time) agentmem.Digest {
	es, _ := a.mem.Load()
	var rs []agentmem.Reaction
	if m, err := a.store.LatestReactions(); err == nil {
		for _, r := range m {
			rs = append(rs, agentmem.Reaction{FindingID: r.FindingID, CheckID: r.CheckID, Reaction: r.Reaction, Reason: r.Reason, At: r.At})
		}
	}
	return agentmem.BuildDigest(es, rs, since, time.Now())
}

// findingsSnapshots builds one open-findings event per repository and a key
// that changes when any count does.
func findingsSnapshots(items []book.Item) ([]events.Event, string) {
	byRepo := map[string][]finding.Finding{}
	for _, it := range items {
		byRepo[it.Location.Repo] = append(byRepo[it.Location.Repo], it.Finding)
	}
	repos := make([]string, 0, len(byRepo))
	for r := range byRepo {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	var es []events.Event
	var key strings.Builder
	for _, r := range repos {
		fs := byRepo[r]
		es = append(es, events.Event{Kind: events.KindFindings, Repo: r, Source: "run", Count: len(fs), Data: snapshotOf(fs)})
		l, _, _ := findingCounts(fs)
		fmt.Fprintf(&key, "%s=%d:%v;", r, len(fs), l)
	}
	return es, key.String()
}

// consoleURL is how a browser on this machine reaches the console.
func consoleURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
