package main

import (
	"os"
	"strings"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
)

// newCloudLink builds the link to Tomosu cloud from the config's `cloud:`
// block. cfg may be nil (no config file and no settings in the environment):
// the link then uses the build's cloud address, or TOMOSU_CLOUD_URL.
func newCloudLink(cfg *config.Config, dataDir string, col cloudclient.Collector) *cloudclient.Link {
	lc := cloudclient.Config{SendPRI: true, Options: cloudclient.Options{Version: brand.Version}}
	if cfg != nil {
		c := cfg.Cloud
		lc.Options.URL, lc.Options.Proxy, lc.Options.CAFile, lc.Options.Timeout = c.URL, c.Proxy, c.CAFile, c.Timeout
		lc.SyncInterval, lc.SendPRI = c.SyncInterval, config.On(c.Channels.PRI)
		lc.LicenseKey = strings.TrimSpace(c.LicenseKey)
	} else {
		lc.Options.URL = strings.TrimSpace(os.Getenv(brand.Env("CLOUD_URL")))
		lc.LicenseKey = strings.TrimSpace(os.Getenv(brand.Env("CLOUD_LICENSE_KEY")))
	}
	link := cloudclient.New(lc, cloudclient.OpenStore(dataDir), col)
	// The "Tomosu free account" model provider uses this sign-in.
	models.SetTomosuAccount(link.ModelAccess)
	// Its requests, like every call to Tomosu cloud, say which install they come from.
	models.SetTomosuInstallID(link.InstallKey)
	return link
}
