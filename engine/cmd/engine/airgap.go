// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Rule delivery commands: pull, import, watch, status, rollback, ui and the
// development registry. Manual and automated use go through the same
// functions (install.Installer.Import); see docs/air-gapped.md.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/install"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/registry"
	"github.com/tomosuai/tomosu/engine/ui"
)

// Exit codes for rule delivery. Stable: scripts depend on them.
const (
	exitOK         = 0
	exitUpToDate   = 10 // pull: nothing new; import: already active
	exitRejected   = 20 // import: bundle failed a check, nothing changed
	exitAuth       = 3  // pull: license token rejected
	exitNetwork    = 4  // pull: registry unreachable
	exitLicense    = 5  // pull: license expired or not entitled
	exitIntegrity  = 6  // pull: download failed verification
	exitNotFound   = 7  // pull: no release on the channel
	defaultUIAddr  = "127.0.0.1:7600"
	defaultRegAddr = "127.0.0.1:7700"
)

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// engineFlags are shared by every command that touches the data directory.
type engineFlags struct {
	dataDir, trust, licenseID *string
}

func addEngineFlags(fs *flag.FlagSet) engineFlags {
	return engineFlags{
		dataDir:   fs.String("data-dir", "", "engine data directory (env "+brand.Env("DATA_DIR")+")"),
		trust:     fs.String("trust", "", "comma-separated trusted public key files (env "+brand.Env("TRUST")+")"),
		licenseID: fs.String("license-id", "", "license id, to accept Pro bundles (env "+brand.Env("LICENSE_ID")+")"),
	}
}

func (f engineFlags) dir() string {
	return expandHome(firstNonEmpty(*f.dataDir, os.Getenv(brand.Env("DATA_DIR")), brand.ConfigDir+"/data"))
}

func (f engineFlags) keyring() (bundle.Keyring, error) {
	t := firstNonEmpty(*f.trust, os.Getenv(brand.Env("TRUST")), ".dev-keys/signing.pub.json")
	return bundle.LoadKeyring(strings.Split(t, ",")...)
}

func (f engineFlags) installer(allowDowngrade bool) (*install.Installer, error) {
	kr, err := f.keyring()
	if err != nil {
		return nil, fmt.Errorf("trusted keys: %w", err)
	}
	return install.New(install.Config{
		DataDir: f.dir(), Keyring: kr, AllowDowngrade: allowDowngrade,
		LicenseID: firstNonEmpty(*f.licenseID, os.Getenv(brand.Env("LICENSE_ID"))),
	})
}

func printJSON(out io.Writer, v any) {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// --- rules pull ---

func rulesPull(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules pull", flag.ContinueOnError)
	channel := fs.String("channel", "community", "community, pro or dev")
	outDir := fs.String("out", "outbox", "directory to write the transfer set into")
	reg := fs.String("registry", "", "registry URL (env "+brand.Env("REGISTRY_URL")+")")
	licFile := fs.String("license-file", "", "file holding the license token (env "+brand.Env("LICENSE_TOKEN")+")")
	trust := fs.String("trust", "", "trusted public keys; verify before writing (env "+brand.Env("TRUST")+")")
	asJSON := fs.Bool("json", false, "machine-readable output")
	timeout := fs.Duration("timeout", 5*time.Minute, "overall time limit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	token := os.Getenv(brand.Env("LICENSE_TOKEN"))
	if *licFile != "" {
		b, err := os.ReadFile(*licFile)
		if err != nil {
			return fmt.Errorf("license file: %w", err)
		}
		token = strings.TrimSpace(string(b))
	}
	c := &registry.Client{BaseURL: firstNonEmpty(*reg, os.Getenv(brand.Env("REGISTRY_URL")), brand.RulesRegistryURL), Token: token}
	o := registry.PullOptions{Channel: *channel, OutDir: *outDir}
	if t := firstNonEmpty(*trust, os.Getenv(brand.Env("TRUST"))); t != "" {
		kr, err := bundle.LoadKeyring(strings.Split(t, ",")...)
		if err != nil {
			return fmt.Errorf("trusted keys: %w", err)
		}
		o.Keyring = kr
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	res, err := c.Pull(ctx, o)
	if err != nil {
		code := 1
		switch {
		case errors.Is(err, registry.ErrAuth):
			code = exitAuth
		case errors.Is(err, registry.ErrNetwork):
			code = exitNetwork
		case errors.Is(err, registry.ErrLicense):
			code = exitLicense
		case errors.Is(err, registry.ErrIntegrity):
			code = exitIntegrity
		case errors.Is(err, registry.ErrNotFound):
			code = exitNotFound
		}
		if *asJSON {
			printJSON(out, map[string]any{"status": "error", "exit_code": code, "error": err.Error()})
			return codeError{code: code}
		}
		return codeError{code: code, msg: "pull failed: " + err.Error()}
	}
	if *asJSON {
		printJSON(out, res)
	} else if res.Status == registry.PullUpToDate {
		fmt.Fprintf(out, "up to date: %s %s already pulled\n", res.Release.Channel, res.Release.Version)
	} else {
		fmt.Fprintf(out, "pulled %s %s into %s: %s\n", res.Release.Channel, res.Release.Version, *outDir, strings.Join(res.Files, ", "))
	}
	if res.Status == registry.PullUpToDate {
		return codeError{code: exitUpToDate}
	}
	return nil
}

// --- rules import ---

func rulesImport(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules import", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	down := fs.Bool("allow-downgrade", false, "accept a bundle older than the active one")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return usageError{"usage: rules import [flags] <bundle|bundle.transfer.json|folder>..."}
	}
	inst, err := ef.installer(*down)
	if err != nil {
		return err
	}
	var results []install.Result
	for _, p := range fs.Args() {
		fi, err := os.Stat(p)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			rs, err := inst.Process(install.Inbox{Dir: p, Grace: time.Nanosecond})
			if err != nil {
				return err
			}
			results = append(results, rs...)
			continue
		}
		r, err := inst.ImportFiles(p, "cli")
		if err != nil {
			return err
		}
		results = append(results, r)
	}
	return reportResults(out, results, *asJSON)
}

func reportResults(out io.Writer, results []install.Result, asJSON bool) error {
	if asJSON {
		printJSON(out, map[string]any{"results": results})
	} else {
		for _, r := range results {
			line := fmt.Sprintf("%s: %s", r.Outcome, r.Name)
			if r.Version != "" {
				line += fmt.Sprintf(" (%s %s, %d checks)", r.Channel, r.Version, r.Checks)
			}
			if r.Reason != "" {
				line += ": " + r.Reason
			}
			fmt.Fprintln(out, line)
		}
		if len(results) == 0 {
			fmt.Fprintln(out, "nothing to import")
		}
	}
	code := exitUpToDate
	for _, r := range results {
		switch r.Outcome {
		case install.Rejected:
			return codeError{code: exitRejected}
		case install.Installed:
			code = exitOK
		}
	}
	if code == exitOK {
		return nil
	}
	return codeError{code: code}
}

// --- rules watch ---

func rulesWatch(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("rules watch", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	inbox := fs.String("inbox", "", "inbox directory (default <data-dir>/inbox)")
	interval := fs.Duration("interval", time.Minute, "how often to look")
	grace := fs.Duration("grace", install.DefaultGrace, "how long an incomplete transfer may take to arrive")
	once := fs.Bool("once", false, "process the inbox once and exit (for cron)")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	inst, err := ef.installer(false)
	if err != nil {
		return err
	}
	ib := install.Inbox{Dir: firstNonEmpty(*inbox, filepath.Join(ef.dir(), "inbox")), Grace: *grace}
	if err := os.MkdirAll(ib.Dir, 0o755); err != nil {
		return err
	}
	if *once {
		rs, err := inst.Process(ib)
		if err != nil {
			return err
		}
		return reportResults(out, rs, *asJSON)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(out, "watching %s every %s (Ctrl-C to stop)\n", ib.Dir, *interval)
	inst.Watch(ctx, ib, *interval, func(rs []install.Result, err error) {
		if err != nil {
			fmt.Fprintln(errw, "inbox:", err)
		}
		_ = reportResults(out, rs, *asJSON)
	})
	return nil
}

// --- rules status / rollback ---

func rulesStatus(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules status", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := install.ReadStatus(ef.dir())
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(out, st)
		return nil
	}
	if a := st.Active; a != nil {
		fmt.Fprintf(out, "active:   %s %s, %d checks, created %s, installed %s via %s\n", a.Channel, a.Version, a.Checks,
			a.CreatedAt.UTC().Format(time.RFC3339), a.InstalledAt.UTC().Format(time.RFC3339), a.Source)
		if a.LicenseExpiresAt != nil {
			fmt.Fprintf(out, "license:  expires %s\n", a.LicenseExpiresAt.UTC().Format(time.RFC3339))
		}
	} else {
		fmt.Fprintln(out, "active:   none (the embedded snapshot is used)")
	}
	if p := st.Previous; p != nil {
		fmt.Fprintf(out, "previous: %s %s\n", p.Channel, p.Version)
	}
	if l := st.LastAttempt(); l != nil {
		fmt.Fprintf(out, "last:     %s via %s at %s %s\n", l.Outcome, l.Source, l.At.UTC().Format(time.RFC3339), l.Reason)
	}
	return nil
}

func rulesRollback(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules rollback", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	inst, err := ef.installer(false)
	if err != nil {
		return err
	}
	r, err := inst.Rollback("cli")
	if err != nil {
		return err
	}
	return reportResults(out, []install.Result{r}, *asJSON)
}

// --- ui ---

func runUI(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	addr := fs.String("addr", defaultUIAddr, "listen address (localhost by default)")
	tokenFile := fs.String("token-file", "", "file holding a fixed UI token (env "+brand.Env("UI_TOKEN")+"); default: a new one-time token")
	inbox := fs.String("inbox", "", "also watch this inbox directory")
	interval := fs.Duration("interval", time.Minute, "inbox poll interval")
	if err := fs.Parse(args); err != nil {
		return err
	}
	inst, err := ef.installer(false)
	if err != nil {
		return err
	}
	token := os.Getenv(brand.Env("UI_TOKEN"))
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
		if err != nil {
			return fmt.Errorf("token file: %w", err)
		}
		token = strings.TrimSpace(string(b))
	}
	oneTime := token == ""
	if oneTime {
		token = ui.NewToken()
	}
	unlock := ui.NewUnlockCode()
	h, err := ui.Handler(ui.Config{Installer: inst, Token: token, InboxDir: *inbox, UnlockCode: unlock})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	if host, _, _ := net.SplitHostPort(ln.Addr().String()); !net.ParseIP(host).IsLoopback() {
		fmt.Fprintf(errw, "warning: the UI is listening on %s, not only on this machine; uploads still need the token\n", ln.Addr())
	}
	fmt.Fprintf(out, "%s UI on http://%s\n", brand.DisplayName, ln.Addr())
	if oneTime {
		fmt.Fprintf(out, "upload token (valid while this process runs): %s\n", token)
	}
	fmt.Fprintf(out, "unlock     %s/unlock/%s  (opens the UI ready to upload; one use, %d minutes)\n", consoleURL(ln.Addr().String()), unlock, int(ui.UnlockTTL.Minutes()))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *inbox != "" {
		if err := os.MkdirAll(*inbox, 0o755); err != nil {
			return err
		}
		go inst.Watch(ctx, install.Inbox{Dir: *inbox}, *interval, func(rs []install.Result, err error) {
			if err != nil {
				fmt.Fprintln(errw, "inbox:", err)
			}
			_ = reportResults(out, rs, false)
		})
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// --- dev registry ---

func devRegistry(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("dev registry", flag.ContinueOnError)
	dir := fs.String("dir", "dist", "directory of signed bundles")
	addr := fs.String("addr", defaultRegAddr, "listen address")
	tokenFile := fs.String("token-file", "", "file holding the token required for pro and dev channels")
	if err := fs.Parse(args); err != nil {
		return err
	}
	token := ""
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
		if err != nil {
			return err
		}
		token = strings.TrimSpace(string(b))
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "development registry for %s on http://%s\n", *dir, ln.Addr())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Handler: registry.DirHandler(*dir, token), ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
