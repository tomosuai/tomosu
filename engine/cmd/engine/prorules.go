// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/prorules"
	"github.com/tomosuai/tomosu/engine/rules"
)

// newProRules keeps the Pro rules of a Pro account current:
// fetched from Tomosu cloud encrypted to this install, opened in memory,
// added to the rules every scan uses. Without a Pro sign-in it does nothing.
func newProRules(cfg *config.Config, ef engineFlags, dataDir string, cloud *cloudclient.Link, live *liveRules) *prorules.Manager {
	pc := prorules.Config{Dir: filepath.Join(dataDir, "prorules"), AllowReadable: econfAllowsReadable(cfg),
		Apply: func(cs []*rules.Check, version string) {
			// Only Pro tier rules go in, so every surface hides their logic.
			var keep []*rules.Check
			for _, c := range cs {
				if c.Tier == rules.TierPro {
					keep = append(keep, c)
				}
			}
			live.setPro(keep, version)
		},
		// The Pro prompts in the same package replace (or wrap) the open system prompts of the model calls; in memory
		// only, and nil takes them out again (at expiry).
		ApplyPrompts: models.SetPromptOverrides}
	// Tomosu cloud's own keys are built in, so nobody has to supply a key file; --trust / TOMOSU_TRUST only add to them.
	pc.Keyring = prorules.CloudKeyring()
	if kr, err := ef.keyring(); err == nil {
		for id, k := range kr {
			pc.Keyring[id] = k
		}
	}
	if cloud != nil {
		pc.Fetch, pc.Entitled, pc.Source = cloud.ProRules, cloud.ProEntitled, cloud.ProSource
	}
	return prorules.New(pc)
}

func econfAllowsReadable(cfg *config.Config) bool {
	return cfg != nil && cfg.Cloud.ProRules.AllowReadable
}

// proInterval is how often Pro rules are fetched: daily unless set.
func proInterval(cfg *config.Config) time.Duration {
	if cfg != nil && cfg.Cloud.ProRules.UpdateInterval > 0 {
		return cfg.Cloud.ProRules.UpdateInterval
	}
	return 24 * time.Hour
}

// proView is the Pro rules as the console sees them: status and refresh,
// never the rules themselves.
type proView struct {
	m        *prorules.Manager
	readable bool
}

func (p proView) Status() prorules.Status           { return p.m.Status() }
func (p proView) Refresh(ctx context.Context) error { return p.m.Refresh(ctx) }
func (p proView) Trigger()                          { p.m.Trigger() }
func (p proView) Readable() bool                    { return p.readable }

// addScanProRules adds the Pro rules to a `scan` when a license key is set (cloud.license_key): the way CI and servers,
// where nobody signs in, get them. The kept package (ciphertext only, in the data folder) is opened first, then a newer
// one is asked for, time-boxed; a failure keeps what is there and the scan goes on with the rules it has. Without a
// license key a scan is unchanged, so an existing CI job never gains findings it did not ask for.
func addScanProRules(cfg *config.Config, ef engineFlags, src *ruleSource, errw io.Writer) {
	key := ""
	if cfg != nil {
		key = strings.TrimSpace(cfg.Cloud.LicenseKey)
	}
	if key == "" {
		key = strings.TrimSpace(os.Getenv(brand.Env("CLOUD_LICENSE_KEY")))
	}
	if key == "" || src == nil {
		return
	}
	link := newCloudLink(cfg, ef.dir(), nil)
	var pro []*rules.Check
	var version string
	pc := prorules.Config{Dir: filepath.Join(ef.dir(), "prorules"), AllowReadable: econfAllowsReadable(cfg),
		Apply: func(cs []*rules.Check, v string) {
			pro, version = nil, v
			for _, c := range cs {
				if c.Tier == rules.TierPro {
					pro = append(pro, c)
				}
			}
		},
		ApplyPrompts: models.SetPromptOverrides,
		Fetch:        link.ProRules, Entitled: link.ProEntitled, Source: link.ProSource}
	pc.Keyring = prorules.CloudKeyring()
	if kr, err := ef.keyring(); err == nil {
		for id, k := range kr {
			pc.Keyring[id] = k
		}
	}
	m := prorules.New(pc)
	if err := m.Load(); err != nil {
		fmt.Fprintf(errw, "warning: pro rules: %v\n", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := m.Refresh(ctx); err != nil {
		fmt.Fprintf(errw, "warning: pro rules: %v\n", err)
	}
	if len(pro) == 0 {
		return
	}
	seen := map[string]bool{}
	for _, c := range src.checks {
		seen[c.ID] = true
	}
	n := 0
	for _, c := range pro {
		if !seen[c.ID] {
			seen[c.ID] = true
			src.checks = append(src.checks, c)
			n++
		}
	}
	src.version += "+pro:" + version
	models.OnFirstProPrompt(func() { fmt.Fprintln(errw, "note: model calls use the Pro prompts (encrypted, not shown)") })
	fmt.Fprintf(errw, "Pro rules: %d in use (with the license key, version %s)\n", n, version)
}
