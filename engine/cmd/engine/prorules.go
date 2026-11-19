package main

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/prorules"
	"github.com/tomosuai/tomosu/engine/rules"
)

// newProRules is the in-engine holder of Pro rules (CLAUDE.md §23). It no longer fetches anything: Pro rules run in the Pro
// program (proexe.go, proassist.go).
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
	// The rule files are no longer sent to the engine (the cloud route was removed): the Pro rules live encrypted inside the Pro
	// program and are opened there with keys (proexe.go). So nothing is fetched here, and an envelope kept from an older
	// version, which holds the rules in a form this user could open, is deleted.
	_ = os.Remove(filepath.Join(pc.Dir, "envelope.json"))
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
