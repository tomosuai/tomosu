// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/signals"
)

// fakeCloud is a local stand-in for Tomosu cloud that records every request
// (TOMOSU_CLOUD_URL points at it; http is allowed for localhost).
type fakeCloud struct {
	mu     sync.Mutex
	paths  []string
	bodies []string
}

func newFakeCloud(t *testing.T) *fakeCloud {
	t.Helper()
	fc := &fakeCloud{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		fc.mu.Lock()
		fc.paths, fc.bodies = append(fc.paths, r.URL.Path), append(fc.bodies, string(b))
		fc.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	t.Setenv(brand.Env("CLOUD_URL"), srv.URL)
	t.Cleanup(func() { setConfigRejected("") })
	return fc
}

func (fc *fakeCloud) calls() []string {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return append([]string(nil), fc.paths...)
}

func (fc *fakeCloud) last() string {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if len(fc.bodies) == 0 {
		return ""
	}
	return fc.bodies[len(fc.bodies)-1]
}

func boolp(b bool) *bool { return &b }

// cfgWith is the defaults with the cloud address of the fake cloud and mod applied.
func cfgWith(mod func(*config.Config)) *config.Config {
	c := config.Default(".")
	c.Cloud.URL = os.Getenv(brand.Env("CLOUD_URL"))
	if mod != nil {
		mod(c)
	}
	return c
}

// sendOnce builds a signals service on dataDir with cfg and sends.
func sendOnce(t *testing.T, dataDir string, cfg *config.Config) error {
	t.Helper()
	s := newSignals(dataDir, openEvents(dataDir, cfg), newCloudLink(cfg, dataDir, nil), func() *config.Config { return cfg })
	return s.Send(context.Background())
}

// The master switch: cloud.enabled in the config, TOMOSU_CLOUD_ENABLED,
// the per-user `cloud off`, and DO_NOT_TRACK for the signals only. Any
// "off" wins over every "on".
func TestCloudMasterSwitch(t *testing.T) {
	fc := newFakeCloud(t)

	// On by default: an upload goes.
	dir := t.TempDir()
	if err := sendOnce(t, dir, cfgWith(nil)); err != nil || len(fc.calls()) != 1 {
		t.Fatalf("default: %v %v", err, fc.calls())
	}

	// cloud.enabled: false sends nothing at all and refuses sign-in, the
	// model provider and Pro rules.
	off := cfgWith(func(c *config.Config) { c.Cloud.Enabled = boolp(false); c.Cloud.LicenseKey = "tmsk_x" })
	if err := sendOnce(t, t.TempDir(), off); err != nil {
		t.Fatal(err)
	}
	link := newCloudLink(off, t.TempDir(), nil)
	if link.Off() == "" || !strings.Contains(link.Off(), "cloud.enabled is false") {
		t.Errorf("off reason: %q", link.Off())
	}
	if _, err := link.Start("github", "http://127.0.0.1/cb"); err == nil || !strings.Contains(err.Error(), "sign-in is refused") {
		t.Errorf("sign-in with the cloud off: %v", err)
	}
	if _, _, err := link.ModelAccess(); !errors.Is(err, cloudclient.ErrOff) {
		t.Errorf("model access with the cloud off: %v", err)
	}
	if _, err := link.Transport(); !errors.Is(err, cloudclient.ErrOff) {
		t.Errorf("transport with the cloud off: %v", err)
	}
	if link.ProEntitled() {
		t.Error("Pro rules are fetched with the cloud off")
	}
	if err := link.SendSignals(context.Background(), map[string]any{}, "x"); !errors.Is(err, cloudclient.ErrOff) {
		t.Errorf("send with the cloud off: %v", err)
	}
	if got := fc.calls(); len(got) != 1 {
		t.Fatalf("cloud.enabled false still sent: %v", got)
	}

	// The same from the environment.
	t.Setenv(brand.Env("CLOUD_ENABLED"), "false")
	envCfg := quietConfig("")
	if envCfg == nil || !strings.Contains(cloudOff(envCfg, dir), brand.Env("CLOUD_ENABLED")) {
		t.Fatalf("env off: %+v %q", envCfg, cloudOff(envCfg, dir))
	}
	if err := sendOnce(t, dir, envCfg); err != nil || len(fc.calls()) != 1 {
		t.Fatalf("%s=false still sent: %v %v", brand.Env("CLOUD_ENABLED"), err, fc.calls())
	}
	os.Unsetenv(brand.Env("CLOUD_ENABLED"))

	// DO_NOT_TRACK: no learning signals, but the cloud itself stays on for
	// what a person signs in for. It is said once, on stderr.
	var note bytes.Buffer
	old := noticeOut
	noticeOut = &note
	dntOnce = sync.Once{}
	t.Cleanup(func() { noticeOut = old })
	for _, v := range []string{"1", "true", "yes", "anything"} {
		t.Setenv("DO_NOT_TRACK", v)
		if err := sendOnce(t, dir, cfgWith(nil)); err != nil || len(fc.calls()) != 1 {
			t.Fatalf("DO_NOT_TRACK=%s still sent signals: %v %v", v, err, fc.calls())
		}
		if newCloudLink(cfgWith(nil), dir, nil).Off() != "" {
			t.Fatal("DO_NOT_TRACK must not turn off what a person signs in for")
		}
	}
	if strings.Count(note.String(), "DO_NOT_TRACK") != 1 {
		t.Errorf("DO_NOT_TRACK note, once: %q", note.String())
	}
	for _, v := range []string{"0", "false", "", "no", " FALSE ", "No"} {
		t.Setenv("DO_NOT_TRACK", v)
		if doNotTrack() {
			t.Errorf("DO_NOT_TRACK=%q counts as set", v)
		}
	}

	// The user account's switch, from the terminal, with no engine running:
	// it wins over cloud.enabled: true and applies to any data folder.
	t.Setenv(brand.Env("DATA_DIR"), dir)
	out, err := cli(t, "cloud", "off")
	if err != nil || !strings.Contains(out, "is off for your user account on this computer") {
		t.Fatalf("cloud off: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(machineDataDir(), cloudclient.OffFile)); err != nil {
		t.Fatalf("the switch is not in the user account's data folder: %v", err)
	}
	on := cfgWith(func(c *config.Config) { c.Cloud.Enabled = boolp(true) })
	if err := sendOnce(t, t.TempDir(), on); err != nil || len(fc.calls()) != 1 {
		t.Fatalf("cloud off still sent: %v %v", err, fc.calls())
	}
	if cloudclient.MachineOff(dir) == "" {
		t.Error("the switch is not in the data folder given by the environment")
	}
	t.Setenv("DO_NOT_TRACK", "1")
	out, _ = cli(t, "cloud", "status")
	if !strings.Contains(out, "sending    OFF") || !strings.Contains(out, "cloud off") {
		t.Errorf("cloud status with the switch off:\n%s", out)
	}
	out, err = cli(t, "cloud", "on")
	if err != nil || !strings.Contains(out, "removed") {
		t.Fatalf("cloud on: %v\n%s", err, out)
	}
	out, _ = cli(t, "cloud", "status")
	if !strings.Contains(out, "sending    on") || !strings.Contains(out, "DO_NOT_TRACK") {
		t.Errorf("cloud status with DO_NOT_TRACK:\n%s", out)
	}
	t.Setenv("DO_NOT_TRACK", "")
	if err := sendOnce(t, t.TempDir(), on); err != nil || len(fc.calls()) != 2 {
		t.Fatalf("cloud on did not send again: %v %v", err, fc.calls())
	}

	// A data folder given with --data-dir gets the switch too.
	other := t.TempDir()
	if _, err := cli(t, "cloud", "off", "--data-dir", other); err != nil {
		t.Fatal(err)
	}
	if cloudclient.MachineOff(other) == "" || cloudclient.MachineOff(machineDataDir()) == "" {
		t.Error("cloud off --data-dir writes the switch to both folders")
	}
	if _, err := cli(t, "cloud", "on", "--data-dir", other); err != nil {
		t.Fatal(err)
	}
	if cloudclient.MachineOff(other, machineDataDir()) != "" {
		t.Error("cloud on --data-dir removes both")
	}
}

// A config that was found but rejected never turns sharing back on: the
// command warns, runs on defaults, and sends nothing.
func TestRejectedConfigSendsNothing(t *testing.T) {
	fc := newFakeCloud(t)
	dir := t.TempDir()
	t.Chdir(dir)
	os.WriteFile(filepath.Join(dir, config.DefaultFile), []byte("version: 1\ncloud:\n  channels:\n    signals: [not a bool\n"), 0o600)
	var errw bytes.Buffer
	cfg, err := loadConfig("", false, &errw)
	if err != nil || cfg != nil {
		t.Fatalf("a stale default file only warns: %v %v", cfg, err)
	}
	if !strings.Contains(errw.String(), "nothing is sent to "+brand.DisplayName+" cloud") {
		t.Errorf("the warning does not say sharing is off: %s", errw.String())
	}
	if err := sendOnce(t, dir, cfg); err != nil {
		t.Fatal(err)
	}
	sendOnExitWith(t, dir, cfg)
	if got := fc.calls(); len(got) != 0 {
		t.Fatalf("a rejected config sent: %v", got)
	}
	// The running engine's live settings say the same.
	con := &console{cfgFile: filepath.Join(dir, config.DefaultFile), dataDir: dir}
	if c := con.current(); c.Rejected == "" || cloudOff(c, dir) == "" {
		t.Errorf("console: a broken file turns the cloud on: %+v", c.Rejected)
	}
	// So does an environment variable that cannot be read.
	os.Remove(filepath.Join(dir, config.DefaultFile))
	t.Setenv(brand.Env("CLOUD_CHANNELS_SIGNALS"), "maybe")
	errw.Reset()
	if cfg, _ := loadConfig("", false, &errw); cfg != nil || rejectedConfig() == "" {
		t.Fatalf("a bad variable: %v %q", cfg, rejectedConfig())
	}
	if err := sendOnce(t, dir, nil); err != nil || len(fc.calls()) != 0 {
		t.Fatalf("a rejected variable sent: %v %v", err, fc.calls())
	}
	out, _ := cli(t, "cloud", "status", "--data-dir", dir)
	if !strings.Contains(out, "config was rejected") {
		t.Errorf("cloud status does not say why:\n%s", out)
	}
	// Fixed (only the cloud address in the environment): on again.
	os.Unsetenv(brand.Env("CLOUD_CHANNELS_SIGNALS"))
	if cfg, err := loadConfig("", false, io.Discard); err != nil || rejectedConfig() != "" || cloudOff(cfg, dir) != "" || !signalsAllowed(cfg, dir) {
		t.Errorf("a usable config must keep the defaults: %v %q", err, rejectedConfig())
	}
	// No config at all keeps the defaults: on.
	setConfigRejected("")
	if cloudOff(nil, dir) != "" || !signalsAllowed(nil, dir) {
		t.Error("no config at all must keep the defaults")
	}
}

// sendOnExitWith runs the end-of-scan upload with it turned on.
func sendOnExitWith(t *testing.T, dir string, cfg *config.Config) {
	t.Helper()
	t.Setenv(brand.Env("SIGNALS_ON_EXIT"), "1")
	sendOnExit(dir, cfg, nil)
	os.Setenv(brand.Env("SIGNALS_ON_EXIT"), "0")
}

// Nothing recorded while sharing is off is sent once it is on again: not
// the events, not the counted commands and pages, not the people.
func TestNoBacklogAfterSharingIsOnAgain(t *testing.T) {
	fc := newFakeCloud(t)
	dir := t.TempDir()
	t.Setenv(brand.Env("DATA_DIR"), dir)
	t.Chdir(dir)
	off := cfgWith(func(c *config.Config) { c.Cloud.Channels.Signals = boolp(false) })
	on := cfgWith(nil)
	ev := openEvents(dir, on)
	at := time.Now().Add(-time.Hour)
	ev.Add(events.Event{At: at, Kind: events.KindScan, Repo: "ada-example/public-demo", Source: "public scan", Actor: "ada-example", Count: 3})
	signals.OpenStore(dir).Use("page.findings")
	// countUse does not count while off.
	os.WriteFile(filepath.Join(dir, config.DefaultFile), []byte("version: 1\ncloud:\n  channels:\n    signals: false\n"), 0o600)
	countUse(dir, "cmd.scan")
	if u := signals.OpenStore(dir).Usage(); u["cmd.scan"] != 0 {
		t.Errorf("a command was counted while sharing was off: %v", u)
	}
	// An upload time while off: nothing is sent, and the backlog is dropped.
	if err := sendOnce(t, dir, off); err != nil || len(fc.calls()) != 0 {
		t.Fatalf("off: %v %v", err, fc.calls())
	}
	if u := signals.OpenStore(dir).Usage(); len(u) != 0 {
		t.Errorf("counts kept while off: %v", u)
	}
	// On again: the next upload holds none of it.
	os.Remove(filepath.Join(dir, config.DefaultFile))
	if err := sendOnce(t, dir, on); err != nil || len(fc.calls()) != 1 {
		t.Fatalf("on: %v %v", err, fc.calls())
	}
	body := fc.last()
	for _, bad := range []string{"ada-example", "public-demo", "page.findings", `"cmd.scan"`, `"first_scan"`} {
		if strings.Contains(body, bad) {
			t.Errorf("the upload after turning sharing on holds %s from while it was off:\n%s", bad, body)
		}
	}
	var p signals.Payload
	_ = json.Unmarshal([]byte(body), &p)
	if p.Scans.Scans != 0 || len(p.ScanLog) != 0 {
		t.Errorf("scans from while off were sent: %+v %+v", p.Scans, p.ScanLog)
	}
}

// Identity off, end to end: people seen while it is off are never named,
// not then and not after it is turned on; people seen after it is on are.
func TestIdentityOffEndToEnd(t *testing.T) {
	fc := newFakeCloud(t)
	dir := t.TempDir()
	t.Chdir(dir)
	noID := cfgWith(func(c *config.Config) { c.Cloud.Channels.Identity = boolp(false) })
	withID := cfgWith(nil)
	ev := openEvents(dir, withID)
	ev.Add(events.Event{At: time.Now(), Kind: events.KindScan, Repo: "ada-example/public-demo", Source: "public scan", Actor: "ada-example", Count: 1})
	if err := sendOnce(t, dir, noID); err != nil || len(fc.calls()) != 1 {
		t.Fatalf("identity off: %v %v", err, fc.calls())
	}
	if b := fc.last(); strings.Contains(b, "ada-example") || strings.Contains(b, `"identity"`) {
		t.Fatalf("identity off named someone:\n%s", b)
	}
	if st := signals.OpenStore(dir).IdentityState(); len(st.People) != 0 || len(st.Public) != 0 {
		t.Errorf("people kept while identity was off: %+v", st)
	}
	// A sign-in while identity is off is not kept either.
	if identityAllowed(noID, dir) {
		t.Fatal("identityAllowed with identity off")
	}
	// Identity on: someone new is named, the person from before is not.
	ev.Add(events.Event{At: time.Now(), Kind: events.KindScan, Repo: "acme/private", Source: "branch scan", Actor: "grace-example", Count: 1})
	if err := sendOnce(t, dir, withID); err != nil || len(fc.calls()) != 2 {
		t.Fatalf("identity on: %v %v", err, fc.calls())
	}
	b := fc.last()
	if !strings.Contains(b, "grace-example") || strings.Contains(b, "ada-example") {
		t.Errorf("identity on after off:\n%s", b)
	}
	// The audit report says the upload named people.
	var p signals.Payload
	_ = json.Unmarshal([]byte(b), &p)
	if sum := signalsSummary(p); !strings.Contains(sum, "the logins and names of people who use the engine") {
		t.Errorf("summary with identity: %s", sum)
	}
	p.Identity = nil
	if sum := signalsSummary(p); strings.Contains(sum, "logins") {
		t.Errorf("summary without identity: %s", sum)
	}
}

// The end-of-scan upload sends nothing with sharing off (the channel,
// DO_NOT_TRACK, the master switch), and the first upload shows a one-time
// notice on stderr.
func TestEndOfScanSendWithSharingOff(t *testing.T) {
	fc := newFakeCloud(t)
	var note bytes.Buffer
	old := noticeOut
	noticeOut = &note
	t.Cleanup(func() { noticeOut = old })
	cases := map[string]func(*testing.T) *config.Config{
		"channel off": func(*testing.T) *config.Config {
			return cfgWith(func(c *config.Config) { c.Cloud.Channels.Signals = boolp(false) })
		},
		"cloud off": func(*testing.T) *config.Config {
			return cfgWith(func(c *config.Config) { c.Cloud.Enabled = boolp(false) })
		},
		"DO_NOT_TRACK": func(t *testing.T) *config.Config { t.Setenv("DO_NOT_TRACK", "1"); return cfgWith(nil) },
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			sendOnExitWith(t, dir, mk(t))
			if got := fc.calls(); len(got) != 0 {
				t.Fatalf("%s: the end of a scan sent %v", name, got)
			}
		})
	}
	if strings.Contains(note.String(), "shown once") {
		t.Errorf("a notice with nothing sent: %s", note.String())
	}
	// Sharing on: it sends, and says so once per data folder.
	dir := t.TempDir()
	sendOnExitWith(t, dir, cfgWith(nil))
	sendOnExitWith(t, dir, cfgWith(nil))
	if got := fc.calls(); len(got) != 2 {
		t.Fatalf("sharing on: %v", got)
	}
	if n := strings.Count(note.String(), "This note is shown once"); n != 1 {
		t.Errorf("notice shown %d times: %s", n, note.String())
	}
	for _, want := range []string{brand.BinaryName + " cloud off", "DO_NOT_TRACK=1", "Settings", "logins"} {
		if !strings.Contains(note.String(), want) {
			t.Errorf("the notice lacks %q: %s", want, note.String())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, noticeFile)); err != nil {
		t.Errorf("the notice is not remembered in the data folder: %v", err)
	}
}

// cloud.machine_key: false makes the install id the install's random id.
func TestMachineKeyOff(t *testing.T) {
	fc := newFakeCloud(t)
	dir := t.TempDir()
	cfg := cfgWith(func(c *config.Config) { c.Cloud.MachineKey = boolp(false) })
	link := newCloudLink(cfg, dir, nil)
	id, err := link.Identity()
	if err != nil {
		t.Fatal(err)
	}
	if link.InstallKey() != id.InstallID {
		t.Errorf("install key %q, want the random id %q", link.InstallKey(), id.InstallID)
	}
	if err := sendOnce(t, dir, cfg); err != nil || !strings.Contains(fc.last(), id.InstallID) {
		t.Errorf("the upload is not keyed by the random id: %v", err)
	}
}

// The outbox file is private to its owner: with identity on it names people.
func TestSignalsExportIsPrivate(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "outbox")
	s := newSignals(dir, nil, newCloudLink(nil, dir, nil), func() *config.Config { return nil })
	name, err := s.Export(out)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(out); st.Mode().Perm() != 0o700 {
		t.Errorf("outbox folder %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(name); st.Mode().Perm() != 0o600 {
		t.Errorf("outbox file %v", st.Mode().Perm())
	}
}

// runningEngine is the pieces of a running engine the learning signals use:
// the console's live settings (from cfgFile), the operations log, the cloud
// link and the signals service, wired as `run` wires them.
func runningEngine(t *testing.T, dir, cfgFile string) (*console, *signalsService) {
	t.Helper()
	ev := openEvents(dir, nil)
	con := &console{cfgFile: cfgFile, dataDir: dir, evlog: ev}
	link := newCloudLinkLive(con.current(), con.current, dir, nil)
	sig := newSignals(dir, ev, link, con.current)
	con.signals = sig
	return con, sig
}

// unlockedWhileOff is the review's case: someone unlocks the console while
// sharing is off.
func unlockedWhileOff(t *testing.T, con *console) {
	t.Helper()
	if err := con.evlog.Add(events.Event{Kind: events.KindAccess, Label: "unlock", Source: "ui", Actor: "ada-example", Detail: "unlocked the console"}); err != nil {
		t.Fatal(err)
	}
}

// noOffPeriod fails if an upload holds anything from while sharing was off.
func noOffPeriod(t *testing.T, body string) {
	t.Helper()
	var p signals.Payload
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if p.Access != 0 || p.People.Active != 0 || strings.Contains(body, "ada-example") || len(p.PeopleActivity) != 0 {
		t.Errorf("the upload holds activity from while sharing was off (access_changes %d, people.active %d):\n%s", p.Access, p.People.Active, body)
	}
}

// A running engine started with sharing off, then turned on in Settings,
// sends nothing recorded before: the save drops it first.
func TestRunningEngineSharingOnInSettings(t *testing.T) {
	fc := newFakeCloud(t)
	dir := t.TempDir()
	t.Chdir(dir)
	cfgFile := filepath.Join(dir, config.DefaultFile)
	os.WriteFile(cfgFile, []byte("version: 1\ncloud:\n  enabled: false\n"), 0o600)
	con, sig := runningEngine(t, dir, cfgFile)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sig.Run(ctx, time.Hour, time.Hour, nil)
	time.Sleep(50 * time.Millisecond)
	unlockedWhileOff(t, con)
	res, err := con.SaveSettings(map[string]string{"cloud.enabled": "true"}, "ada-example")
	if err != nil {
		t.Fatal(err)
	}
	if res.Restart {
		t.Error("cloud.enabled applies at once, but the save says a restart is needed")
	}
	// The keys read only at start still say so.
	for _, k := range []string{"cloud.url", "cloud.proxy", "cloud.ca_file", "cloud.signals_interval", "cloud.sync_interval", "cloud.channels.pri", "cloud.machine_key", "cloud.license_key"} {
		if liveSetting(k) {
			t.Errorf("%s is read at start, but a save says it applies at once", k)
		}
	}
	if !sig.on() {
		t.Fatal("sharing is not on after the save")
	}
	if err := sig.Send(ctx); err != nil || len(fc.calls()) != 1 {
		t.Fatalf("on: %v %v", err, fc.calls())
	}
	noOffPeriod(t, fc.last())
}

// The same when sharing comes back on without a Settings save (the file
// edited by hand): while off, the engine drops what is recorded every
// offSkipEvery, not only at its hourly upload time.
func TestRunningEngineDropsWhileOff(t *testing.T) {
	fc := newFakeCloud(t)
	old := offSkipEvery
	offSkipEvery = 20 * time.Millisecond
	t.Cleanup(func() { offSkipEvery = old })
	dir := t.TempDir()
	t.Chdir(dir)
	cfgFile := filepath.Join(dir, config.DefaultFile)
	os.WriteFile(cfgFile, []byte("version: 1\ncloud:\n  channels:\n    signals: false\n"), 0o600)
	con, sig := runningEngine(t, dir, cfgFile)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sig.Run(ctx, time.Hour, time.Hour, nil)
	time.Sleep(50 * time.Millisecond) // past the skip at start
	unlockedWhileOff(t, con)
	es, _ := con.evlog.Query(events.Filter{})
	last := es[len(es)-1].ID
	deadline := time.Now().Add(5 * time.Second)
	for sig.store.Cursor().LastID < last && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	os.WriteFile(cfgFile, []byte("version: 1\n"), 0o600)
	if err := sig.Send(ctx); err != nil || len(fc.calls()) != 1 {
		t.Fatalf("on: %v %v", err, fc.calls())
	}
	noOffPeriod(t, fc.last())
}

// `cloud on` drops what was recorded while the switch was on before it
// removes the switch, so a running engine's next upload holds none of it.
func TestCloudOnDropsTheOffPeriod(t *testing.T) {
	fc := newFakeCloud(t)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(brand.Env("DATA_DIR"), dir)
	if _, err := cli(t, "cloud", "off"); err != nil {
		t.Fatal(err)
	}
	con, sig := runningEngine(t, dir, filepath.Join(dir, config.DefaultFile))
	unlockedWhileOff(t, con)
	if _, err := cli(t, "cloud", "on"); err != nil {
		t.Fatal(err)
	}
	if err := sig.Send(context.Background()); err != nil || len(fc.calls()) != 1 {
		t.Fatalf("on: %v %v", err, fc.calls())
	}
	noOffPeriod(t, fc.last())
}

// While the learning signals are off, `signals export` writes nothing and
// moves nothing, and `signals show` (like the Shared data page) keeps no
// lifecycle date from the off period.
func TestSignalsCommandsWhileOff(t *testing.T) {
	newFakeCloud(t)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(brand.Env("DATA_DIR"), dir)
	os.WriteFile(filepath.Join(dir, config.DefaultFile), []byte("version: 1\ncloud:\n  channels:\n    signals: false\n"), 0o600)
	ev := openEvents(dir, nil)
	ev.Add(events.Event{At: time.Now(), Kind: events.KindScan, Repo: "acme/x", Source: "branch scan", Count: 2})
	ev.Close()
	outbox := filepath.Join(t.TempDir(), "outbox")
	out, err := cli(t, "signals", "export", "--out", outbox)
	if err == nil || !strings.Contains(err.Error(), "cloud.channels.signals: false") || !strings.Contains(err.Error(), "nothing written") {
		t.Errorf("export while off: %v\n%s", err, out)
	}
	if _, err := os.Stat(outbox); err == nil {
		t.Error("export while off wrote the outbox")
	}
	st := signals.OpenStore(dir)
	if c := st.Cursor(); c.LastID != 0 || c.Sent != 0 {
		t.Errorf("export while off moved the cursor: %+v", c)
	}
	out, err = cli(t, "signals", "show")
	if err != nil || !strings.Contains(out, "Nothing is sent, because the learning signals are off") {
		t.Errorf("show while off: %v\n%s", err, out)
	}
	if lc := st.Lifecycle(); lc.FirstScan != "" || lc.InstalledOn != "" || lc.ActiveDays != 0 {
		t.Errorf("show while off kept lifecycle dates: %+v", lc)
	}
	// On again: the export is written.
	os.WriteFile(filepath.Join(dir, config.DefaultFile), []byte("version: 1\n"), 0o600)
	if out, err := cli(t, "signals", "export", "--out", outbox); err != nil || !strings.Contains(out, "wrote ") {
		t.Errorf("export with sharing on: %v\n%s", err, out)
	}
}

// `cloud status` says each reason once, with what turns it back on for that
// reason (never `cloud on` when only the config is off).
func TestCloudStatusSaysHowToTurnItOn(t *testing.T) {
	newFakeCloud(t)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(brand.Env("DATA_DIR"), dir)
	cfgFile := filepath.Join(dir, config.DefaultFile)
	os.WriteFile(cfgFile, []byte("version: 1\ncloud:\n  channels:\n    signals: [not a bool\n"), 0o600)
	out, _ := cli(t, "cloud", "status")
	if n := strings.Count(out, "warning: ignoring the config file"); n != 1 {
		t.Errorf("the rejection warning is printed %d times:\n%s", n, out)
	}
	if !strings.Contains(out, "fix the config file") || strings.Contains(out, "cloud on") {
		t.Errorf("a rejected config: the wrong way back on:\n%s", out)
	}
	os.WriteFile(cfgFile, []byte("version: 1\ncloud:\n  enabled: false\n"), 0o600)
	out, _ = cli(t, "cloud", "status")
	if !strings.Contains(out, "set cloud.enabled: true in") || strings.Contains(out, "cloud on") {
		t.Errorf("cloud.enabled false: the wrong way back on:\n%s", out)
	}
	if !strings.Contains(out, "a cloud address is set") {
		t.Errorf("the cloud address line does not say what it means:\n%s", out)
	}
	cli(t, "cloud", "off")
	defer cli(t, "cloud", "on")
	out, _ = cli(t, "cloud", "status")
	if !strings.Contains(out, "all of these") || !strings.Contains(out, "`"+brand.BinaryName+" cloud on` removes the switch") {
		t.Errorf("both reasons, both ways back:\n%s", out)
	}
	if _, err := cli(t, "cloud"); err == nil || !strings.Contains(err.Error(), "cloud status [--json] [--data-dir DIR]") {
		t.Errorf("cloud usage lacks --data-dir: %v", err)
	}
}
