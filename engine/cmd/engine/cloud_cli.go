package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// runCloud is `cloud status|logout`: what this engine's link to Tomosu cloud
// is doing, and how to end it. Signing up and syncing happen in the running
// engine (the PRI card in the console); these commands only read the local
// state in the data folder, or forget it.
func runCloud(args []string, out, errw io.Writer) error {
	usage := usageError{fmt.Sprintf("usage: %[1]s cloud status [--json] | %[1]s cloud logout | %[1]s cloud login|sync|backfill|logout --engine URL", brand.BinaryName)}
	if len(args) == 0 {
		return usage
	}
	switch {
	case args[0] == "login" || args[0] == "sync" || args[0] == "backfill":
		return runCloudEngine(args[0], args[1:], out, errw)
	case args[0] == "logout" && wantsEngine(args[1:]):
		return runCloudEngine("logout", args[1:], out, errw)
	}
	fs := flag.NewFlagSet("cloud "+args[0], flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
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
	link := newCloudLink(cfg, ef.dir(), nil)

	switch args[0] {
	case "status":
		st := link.Status()
		if *asJSON {
			return json.NewEncoder(out).Encode(st)
		}
		open := "not open yet in this build"
		if st.Open {
			open = "open"
		}
		fmt.Fprintf(out, "cloud      %s (%s)\n", st.CloudURL, open)
		switch {
		case st.SignedIn:
			fmt.Fprintf(out, "sign-in    signed in as %s (until %s)\n", st.Email, st.ExpiresAt.Format("2006-01-02"))
		case st.Expired:
			fmt.Fprintf(out, "sign-in    expired for %s: sign in again from the PRI card in the console\n", st.Email)
		default:
			fmt.Fprintln(out, "sign-in    not signed in: no PRI measurements are sent")
		}
		// Learning signals do not need a sign-in: say so, so "not signed in"
		// is never read as "nothing leaves this engine".
		if cfg == nil || config.On(cfg.Cloud.Channels.Signals) {
			who := "under this install's id (anonymous)"
			if st.SignedIn {
				who = "linked to the signed-in account"
			}
			fmt.Fprintf(out, "signals    learning signals on, %s; see `%s signals show`, turn off with cloud.channels.signals: false\n", who, brand.BinaryName)
		} else {
			fmt.Fprintln(out, "signals    learning signals off (cloud.channels.signals)")
		}
		if !st.LastSync.IsZero() {
			fmt.Fprintf(out, "last sync  %s\n", st.LastSync.Local().Format("2006-01-02 15:04"))
		}
		if st.LastError != "" {
			fmt.Fprintf(out, "last error %s\n", st.LastError)
		}
		fmt.Fprintf(out, "scores     %d cached; PRI channel %s\n", st.Scores, map[bool]string{true: "on", false: "off (cloud.channels.pri)"}[st.Enabled])
		return nil
	case "logout":
		if err := link.SignOut(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Signed out of Tomosu cloud. The cached scores were removed and no more PRI measurements are sent. Learning signals follow cloud.channels.signals.")
		return nil
	}
	return usage
}
