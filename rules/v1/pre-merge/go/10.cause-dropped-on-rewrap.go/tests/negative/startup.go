package gateway

import (
	"fmt"
	"os"
)

type Plugin struct{ path string }

// Provision runs once while the configuration loads; the error is printed and start-up stops.
func (p *Plugin) Provision() error {
	if _, err := os.Stat(p.path); err != nil {
		return fmt.Errorf("plugin path %s: %v", p.path, err)
	}
	return nil
}

func setupListener(addr string) error {
	if addr == "" {
		err := fmt.Errorf("empty")
		return fmt.Errorf("listener %q: %v", addr, err)
	}
	return nil
}
