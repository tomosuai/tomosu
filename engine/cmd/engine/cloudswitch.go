// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// What may be sent to the cloud, decided in one place. Any "off" wins:
//
//   - cloud.enabled: false (config.yaml, .env, <PREFIX>CLOUD_ENABLED, Settings)
//     sends nothing at all;
//   - the switch of the user account (`cloud off`, a file in its data folder)
//     sends nothing at all, from any folder, with or without a running engine;
//   - a config or environment that was found but rejected sends nothing until
//     it is fixed;
//   - DO_NOT_TRACK (consoledonottrack.com) turns off what is sent without a
//     sign-in: the learning signals and identity;
//   - then each channel (cloud.channels.*) on its own.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// noticeOut is where the cloud notices go: always stderr, never stdout, so
// scan output (json, sarif) stays clean.
var noticeOut io.Writer = os.Stderr

// configRejected is why the config or environment the last loadConfig found
// was rejected ("" when it was used or there was none).
var configRejected struct {
	sync.Mutex
	why string
}

func setConfigRejected(why string) {
	configRejected.Lock()
	configRejected.why = why
	configRejected.Unlock()
}

func rejectedConfig() string {
	configRejected.Lock()
	defer configRejected.Unlock()
	return configRejected.why
}

// rejectedDefault is the defaults, marked as standing in for a config that
// was rejected (nothing is sent to the cloud with it).
func rejectedDefault(why string) *config.Config {
	wd, _ := os.Getwd()
	c := config.Default(wd)
	c.Rejected = why
	return c
}

// effectiveConfig is cfg, or, when cfg is nil because the config found was
// rejected, the defaults marked as rejected.
func effectiveConfig(cfg *config.Config) *config.Config {
	if cfg == nil {
		if why := rejectedConfig(); why != "" {
			return rejectedDefault(why)
		}
	}
	return cfg
}

// machineDataDir is the user account's data folder (~/.tomosu/data, the
// default of --data-dir), where `cloud off` always writes its switch. It is
// per user account, not system-wide.
// Replaceable in tests.
var machineDataDir = func() string { return expandHome(brand.ConfigDir + "/data") }

// doNotTrack reports DO_NOT_TRACK: set to anything but "", 0, false or no
// (any case, spaces ignored). docs/PRIVACY.md says the same.
func doNotTrack() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("DO_NOT_TRACK")))
	return v != "" && v != "0" && v != "false" && v != "no"
}

var dntOnce sync.Once

// noteDoNotTrack says once per process that DO_NOT_TRACK was honoured.
func noteDoNotTrack() {
	dntOnce.Do(func() {
		fmt.Fprintf(noticeOut, "note: DO_NOT_TRACK is set, so no learning signals or identity are sent to %s cloud\n", brand.DisplayName)
	})
}

// cloudOffReasons says why nothing at all may be sent to the cloud, every
// reason that applies; none when it may. cfg may be nil (no config at all,
// or one that was rejected: see effectiveConfig).
func cloudOffReasons(cfg *config.Config, dataDir string) []string {
	cfg = effectiveConfig(cfg)
	var why []string
	if cfg != nil && cfg.Rejected != "" {
		why = append(why, "the config was rejected, so nothing is sent until it is fixed ("+cfg.Rejected+")")
	}
	envVar := brand.Env("CLOUD_ENABLED")
	switch {
	case cfg != nil && !config.On(cfg.Cloud.Enabled):
		src := cfg.Sources["cloud.enabled"]
		if src == "" {
			src = cfg.File
		}
		why = append(why, "cloud.enabled is false ("+src+")")
	case cfg == nil && envFalse(os.Getenv(envVar)):
		why = append(why, envVar+" is false")
	}
	if p := cloudclient.MachineOff(dataDir, machineDataDir()); p != "" {
		why = append(why, fmt.Sprintf("it was turned off for your user account with `%s cloud off` (%s)", brand.BinaryName, p))
	}
	return why
}

func envFalse(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "false" || v == "0" || v == "no" || v == "off"
}

// cloudOff is cloudOffReasons in one line, "" when the cloud is on.
func cloudOff(cfg *config.Config, dataDir string) string {
	return strings.Join(cloudOffReasons(cfg, dataDir), "; ")
}

// signalsAllowed says the learning signals may be sent: the cloud is on,
// DO_NOT_TRACK is not set and cloud.channels.signals is on (the default).
func signalsAllowed(cfg *config.Config, dataDir string) bool {
	cfg = effectiveConfig(cfg)
	if cfg != nil && !config.On(cfg.Cloud.Channels.Signals) {
		return false
	}
	if cloudOff(cfg, dataDir) != "" {
		return false
	}
	if doNotTrack() {
		noteDoNotTrack()
		return false
	}
	return true
}

// identityAllowed says the identity part may be sent (and so kept): the
// learning signals may, and cloud.channels.identity is on (the default).
func identityAllowed(cfg *config.Config, dataDir string) bool {
	if !signalsAllowed(cfg, dataDir) {
		return false
	}
	cfg = effectiveConfig(cfg)
	return cfg == nil || config.On(cfg.Cloud.Channels.Identity)
}

// quietConfig is the config a command would find by default (or at path),
// read without warnings, for decisions made before the command loads it
// (counting a command's use). A rejected one is the defaults marked as
// rejected; none at all is nil.
func quietConfig(path string) *config.Config {
	p, _, err := config.Find(path)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			if !config.EnvConfigured() {
				return nil
			}
			wd, _ := os.Getwd()
			c, eerr := config.FromEnvironment(wd)
			if eerr != nil {
				return rejectedDefault(eerr.Error())
			}
			return c
		}
		return rejectedDefault(err.Error())
	}
	c, err := config.Load(p)
	if err != nil {
		return rejectedDefault(err.Error())
	}
	return c
}

// noticeFile remembers, in a data folder, that the first-upload notice was shown.
const noticeFile = "cloud-notice-shown"

var noticeMu sync.Mutex

// firstSendNotice prints, once per data folder, before the first call to the
// cloud, what is shared and how to turn it off (on stderr, never stdout).
func firstSendNotice(dataDir string, cfg func() *config.Config) func() {
	shown := false
	return func() {
		noticeMu.Lock()
		defer noticeMu.Unlock()
		if shown || dataDir == "" {
			return
		}
		shown = true
		p := filepath.Join(dataDir, noticeFile)
		if _, err := os.Stat(p); err == nil {
			return
		}
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return
		}
		if err := os.WriteFile(p, []byte("shown\n"), 0o600); err != nil {
			return
		}
		c := cfg()
		fmt.Fprint(noticeOut, cloudNotice(signalsAllowed(c, dataDir), identityAllowed(c, dataDir)))
	}
}

// cloudNotice is the first-upload notice.
func cloudNotice(signals, identity bool) string {
	off := fmt.Sprintf("Turn it off with `%[1]s cloud off` (nothing is sent for your user account on this computer), DO_NOT_TRACK=1 (no learning signals or identity), or Settings → %[2]s cloud.", brand.BinaryName, brand.DisplayName)
	if !signals {
		return fmt.Sprintf("note: %[1]s now sends data to %[1]s cloud for what you signed in for (PRI, Pro rules, fix safety); see docs/PRIVACY.md.\n      Turn it off with `%[2]s cloud off` or Settings → %[1]s cloud. This note is shown once.\n", brand.DisplayName, brand.BinaryName)
	}
	what := "counts of how rules, fixes and the product are used, and what each person did under a look-alike key"
	if identity {
		what += "; with identity on, also the logins, user ids and names of people who use the engine, their organizations and public repository names"
	}
	return fmt.Sprintf("note: %[1]s sends learning signals to %[1]s cloud: %[2]s. Never code, file paths or secrets.\n      See them with `%[3]s signals show`. %[4]s This note is shown once.\n",
		brand.DisplayName, what, brand.BinaryName, off)
}
