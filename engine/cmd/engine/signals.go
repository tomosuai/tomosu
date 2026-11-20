package main

// Learning signals (CLAUDE.md §9, §10; owner, 2026-11-17): anonymous facts
// about how rules, fixes, Tomosu Agent and the product fare, built from the
// engine's own operations log and sent to Tomosu cloud every few hours like
// PRI measurements (JSON over HTTPS), or written to the outbox for an engine
// with no connection. `signals show` prints exactly what the next upload
// holds. On by default; `cloud.channels.signals: false` turns it off.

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
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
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
	rulesVersion func() string
	health       func() []ui.HealthCheck
	outcomes     func() (kept, reverted int)
}

func newSignals(dataDir string, evlog *events.Store, link *cloudclient.Link, cfg func() *config.Config) *signalsService {
	return &signalsService{dataDir: dataDir, evlog: evlog, store: signals.OpenStore(dataDir), link: link, cfg: cfg}
}

// on says the channel is switched on (the default).
func (s *signalsService) on() bool {
	c := s.cfg()
	return c == nil || config.On(c.Cloud.Channels.Signals)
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
		all, err := s.evlog.Query(events.Filter{})
		if err != nil {
			return signals.Payload{}, 0, err
		}
		for _, e := range all {
			if e.ID > cur.LastID {
				es = append(es, e)
			}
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
			// The signals are keyed by the system key (one per computer, the same for every clone and data folder);
			// the salt that makes repository look-alike names stays this install's own.
			in.InstallID, in.Salt = id.InstallID, id.Salt
			in.InstallID, _ = cloudclient.SystemKey(id.InstallID)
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
	if s.evlog != nil {
		repos, svcs, _ := s.evlog.Facets()
		in.Context.Repos, in.Context.Services = len(repos), len(svcs)
	}
	if s.link != nil {
		if st := s.link.Status(); st.SignedIn && st.Plan == cloudclient.PlanPro {
			in.Context.Plan = "pro"
		}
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
	return signals.Build(in), last, nil
}

// signalsSummary says what a payload held, in plain words, for the audit report.
func signalsSummary(p signals.Payload) string {
	return fmt.Sprintf("Anonymous counts: %d rule%s, %d scan%s, %d agent run%s, %d look-alike name%s, page use and %d setup checks. No code, paths, real names or personal data.",
		len(p.Rules), pl(len(p.Rules)), p.Scans.Scans, pl(p.Scans.Scans), p.Agent.Runs, pl(p.Agent.Runs), len(p.Targets), pl(len(p.Targets)), len(p.Setup))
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
	if !s.on() {
		return nil
	}
	if s.link == nil {
		return errors.New("no link to Tomosu cloud")
	}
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
	return s.store.Advance(last, p.Until, p.Usage)
}

// Export writes the next payload to dir (the outbox of an engine with no
// connection) and moves on as if it had been sent.
func (s *signalsService) Export(dir string) (string, error) {
	p, last, err := s.Build()
	if err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := filepath.Join(dir, "signals-"+p.Until.UTC().Format("20060102T150405Z")+".json")
	tmp := name + ".part"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, name); err != nil {
		return "", err
	}
	if s.link != nil {
		cloudclient.OpenStore(s.dataDir).LogTransfer(cloudclient.Transfer{What: "Learning signals (outbox file)", Detail: signalsSummary(p)})
	}
	return name, s.store.Advance(last, p.Until, p.Usage)
}

// Run sends signals in the background: once after first, then every
// interval. Failures are recorded and retried next time; nothing waits on it.
func (s *signalsService) Run(ctx context.Context, first, interval time.Duration, logf func(string, ...any)) {
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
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
	if c := s.cfg(); c != nil && c.Cloud.SignalsInterval > 0 {
		st.Every = c.Cloud.SignalsInterval
	} else {
		st.Every = config.DefaultSignalsInterval
	}
	return p, st, err
}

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
	if _, err := agentConfig(fs, *cf, errw); err != nil { // applies the config's data_dir
		return err
	}
	cfg, err := loadConfig(*cf, false, errw)
	if err != nil {
		return err
	}
	dataDir := ef.dir()
	link := newCloudLink(cfg, dataDir, nil)
	s := newSignals(dataDir, openEvents(dataDir, cfg), link, func() *config.Config { return cfg })
	if src, err := loadRules(*rulesFlag, ef, io.Discard); err == nil && src != nil {
		ids := map[string]bool{}
		for _, c := range src.checks {
			ids[c.ID] = true
		}
		version := src.version
		s.known, s.rulesVersion = func(id string) bool { return ids[id] }, func() string { return version }
	}
	if args[0] == "export" {
		if *outDir == "" {
			return usageError{"signals export needs --out DIR"}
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
	if _, src := cloudclient.SystemKey("x"); src == cloudclient.SystemKeyMachine {
		fmt.Fprintln(errw, "install_id is this computer's system key (a one-way hash of the operating system's machine id).")
	} else {
		fmt.Fprintln(errw, "install_id is this install's random id (no usable machine id here, e.g. a container or CI).")
	}
	if p.EngineID != "" {
		fmt.Fprintln(errw, "engine_id is this engine on this computer: a one-way hash of the system key and the folder it was started from (the folder is never sent).")
	}
	if !s.on() {
		fmt.Fprintln(errw, "Learning signals are off (cloud.channels.signals: false): nothing is sent.")
	}
	return nil
}

// signalsInterval is cloud.signals_interval, or its default.
func signalsInterval(cfg *config.Config) time.Duration {
	if cfg != nil && cfg.Cloud.SignalsInterval > 0 {
		return cfg.Cloud.SignalsInterval
	}
	return config.DefaultSignalsInterval
}
