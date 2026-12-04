// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"net/http"
	"os"
	"strings"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
)

// newCloudLink builds the link to Tomosu cloud from the config's `cloud:`
// block. cfg may be nil (no config file and no settings in the environment):
// the link then uses the build's cloud address, or TOMOSU_CLOUD_URL. A config
// that was found but rejected turns the link off (see cloudOffReasons).
func newCloudLink(cfg *config.Config, dataDir string, col cloudclient.Collector) *cloudclient.Link {
	eff := effectiveConfig(cfg)
	return newCloudLinkLive(cfg, func() *config.Config { return eff }, dataDir, col)
}

// newCloudLinkLive is newCloudLink with the switches read from live (the
// running engine's settings as they are now) at every call, so turning the
// cloud off in Settings, or with `cloud off`, stops it at once.
func newCloudLinkLive(cfg *config.Config, live func() *config.Config, dataDir string, col cloudclient.Collector) *cloudclient.Link {
	lc := cloudclient.Config{SendPRI: true, Options: cloudclient.Options{Version: brand.Version}}
	if cfg != nil {
		c := cfg.Cloud
		lc.Options.URL, lc.Options.Proxy, lc.Options.CAFile, lc.Options.Timeout = c.URL, c.Proxy, c.CAFile, c.Timeout
		lc.SyncInterval, lc.SendPRI = c.SyncInterval, config.On(c.Channels.PRI)
		lc.LicenseKey = strings.TrimSpace(c.LicenseKey)
		lc.InstallKeyOnly = !config.On(c.MachineKey)
	} else {
		lc.Options.URL = strings.TrimSpace(os.Getenv(brand.Env("CLOUD_URL")))
		lc.LicenseKey = strings.TrimSpace(os.Getenv(brand.Env("CLOUD_LICENSE_KEY")))
		lc.InstallKeyOnly = envFalse(os.Getenv(brand.Env("CLOUD_MACHINE_KEY")))
	}
	lc.Off = func() string { return cloudOff(live(), dataDir) }
	lc.BeforeSend = firstSendNotice(dataDir, live)
	link := cloudclient.New(lc, cloudclient.OpenStore(dataDir), col)
	// The "Tomosu free account" model provider uses this sign-in.
	models.SetTomosuAccount(link.ModelAccess)
	// Its requests, like every call to Tomosu cloud, say which install they
	// come from, and go through cloud.proxy and cloud.ca_file.
	models.SetTomosuInstallID(link.InstallKey)
	models.SetTomosuTransport(func() (http.RoundTripper, error) { return link.Transport() })
	return link
}
