package main

import (
	"context"
	"path/filepath"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/prorules"
	"github.com/tomosuai/tomosu/engine/rules"
)

// newProRules keeps the Pro rules of a Pro account current (CLAUDE.md §23):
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
		}}
	// Tomosu cloud's own keys are built in, so nobody has to supply a key file; --trust / TOMOSU_TRUST only add to them.
	pc.Keyring = prorules.CloudKeyring()
	if kr, err := ef.keyring(); err == nil {
		for id, k := range kr {
			pc.Keyring[id] = k
		}
	}
	if cloud != nil {
		pc.Fetch, pc.Entitled = cloud.ProRules, cloud.ProEntitled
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
