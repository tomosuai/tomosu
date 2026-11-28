package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// runCloud is `cloud status|logout|off|on`: what this engine's link to
// Tomosu cloud is doing, how to end it, and the machine-wide off switch.
// Signing up and syncing happen in the running engine (the PRI card in the
// console); these commands only read the local state in the data folder, or
// change it.
func runCloud(args []string, out, errw io.Writer) error {
	usage := usageError{fmt.Sprintf("usage: %[1]s cloud status [--json] | %[1]s cloud off | %[1]s cloud on | %[1]s cloud logout | %[1]s cloud login|sync|backfill|logout --engine URL", brand.BinaryName)}
	if len(args) == 0 {
		return usage
	}
	switch {
	case args[0] == "off" || args[0] == "on":
		return cloudSwitch(args[0] == "off", args[1:], out, errw)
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
	dataDir := ef.dir()
	link := newCloudLink(cfg, dataDir, nil)
	eff := effectiveConfig(cfg)

	switch args[0] {
	case "status":
		st := link.Status()
		if *asJSON {
			return json.NewEncoder(out).Encode(struct {
				cloudclient.Status
				OffReasons []string `json:"off_reasons,omitempty"`
				DoNotTrack bool     `json:"do_not_track,omitempty"`
				Signals    bool     `json:"signals"`
				Identity   bool     `json:"identity"`
			}{st, cloudOffReasons(eff, dataDir), doNotTrack(), signalsAllowed(eff, dataDir), identityAllowed(eff, dataDir)})
		}
		open := "not open yet in this build"
		if st.Open {
			open = "open"
		}
		fmt.Fprintf(out, "cloud      %s (%s)\n", st.CloudURL, open)
		if why := cloudOffReasons(eff, dataDir); len(why) > 0 {
			fmt.Fprintln(out, "sending    OFF: nothing is sent to "+brand.DisplayName+" cloud, and sign-in is refused")
			for _, w := range why {
				fmt.Fprintf(out, "           because %s\n", w)
			}
			fmt.Fprintf(out, "           (`%s cloud on` removes the machine-wide switch; cloud.enabled: true turns the setting back on)\n", brand.BinaryName)
			return nil
		}
		fmt.Fprintf(out, "sending    on (cloud.enabled; turn everything off with `%s cloud off`)\n", brand.BinaryName)
		if doNotTrack() {
			fmt.Fprintln(out, "           DO_NOT_TRACK is set: no learning signals or identity; what you sign in for still works")
		}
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
		switch {
		case signalsAllowed(eff, dataDir):
			who := "under this install's id, with no sign-in"
			if st.SignedIn {
				who = "linked to the signed-in account"
			}
			fmt.Fprintf(out, "signals    learning signals on, %s; see `%s signals show`, turn off with cloud.channels.signals: false or DO_NOT_TRACK=1\n", who, brand.BinaryName)
			if identityAllowed(eff, dataDir) {
				fmt.Fprintln(out, "identity   on: the logins, user ids and names of people who use the engine, their organizations and public repository names (cloud.channels.identity)")
			} else {
				fmt.Fprintln(out, "identity   off (cloud.channels.identity)")
			}
		case doNotTrack():
			fmt.Fprintln(out, "signals    learning signals and identity off (DO_NOT_TRACK)")
		default:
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
		fmt.Fprintf(out, "Signed out of %[1]s cloud. The cached scores were removed and no more PRI measurements are sent. Learning signals follow cloud.channels.signals; `%[2]s cloud off` sends nothing at all.\n", brand.DisplayName, brand.BinaryName)
		return nil
	}
	return usage
}

// cloudSwitch is `cloud off` and `cloud on`: the machine-wide switch, kept
// as a file in the machine-wide data folder (the default of --data-dir, used
// by `scan` from any folder and by `run`) and, when another data folder is
// given (--data-dir, the environment or the config's data_dir), in that one
// too. It needs no running engine; a running one stops sending at once.
func cloudSwitch(off bool, args []string, out, errw io.Writer) error {
	name := map[bool]string{true: "off", false: "on"}[off]
	fs := flag.NewFlagSet("cloud "+name, flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usageError{fmt.Sprintf("usage: %s cloud %s [--data-dir DIR]", brand.BinaryName, name)}
	}
	// Applies the config's data_dir. A broken config never stops the switch.
	_, _ = agentConfig(fs, *cf, io.Discard)
	dirs := []string{machineDataDir()}
	if d := ef.dir(); d != dirs[0] {
		dirs = append(dirs, d)
	}
	for _, d := range dirs {
		if err := cloudclient.SetMachineOff(d, off); err != nil {
			return fmt.Errorf("cloud %s: %w", name, err)
		}
	}
	if off {
		fmt.Fprintf(out, "%s cloud is off on this computer: nothing is sent to it from any folder (learning signals, identity, PRI, Pro rules, fix safety, model calls through the cloud, CI/CD check), and sign-in is refused.\n", brand.DisplayName)
		fmt.Fprintf(out, "Saved in %s. `%s cloud on` turns it back on; nothing recorded meanwhile is sent.\n", strings.Join(dirs, " and "), brand.BinaryName)
		return nil
	}
	fmt.Fprintf(out, "The machine-wide off switch is removed (%s).\n", strings.Join(dirs, " and "))
	cfg := quietConfig(*cf)
	if why := cloudOff(cfg, ef.dir()); why != "" {
		fmt.Fprintf(out, "%s cloud is still off: %s.\n", brand.DisplayName, why)
	} else {
		fmt.Fprintf(out, "%s cloud is on again; the channels in Settings (cloud.channels.*) decide what is sent. `%s cloud status` shows it.\n", brand.DisplayName, brand.BinaryName)
	}
	return nil
}
