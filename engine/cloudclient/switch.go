// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// The master switch: with the link off, nothing at all is sent to the cloud
// (no learning signals, PRI, outcomes, Pro rules, team lookup, model calls
// through the cloud or CI/CD check), and sign-in is refused.

// ErrOff is a call made while the link to the cloud is turned off.
var ErrOff = errors.New(brand.DisplayName + " cloud is turned off on this engine")

// OffError says why the link is off.
type OffError struct{ Reason string }

func (e *OffError) Error() string {
	return fmt.Sprintf("%s cloud is turned off on this engine (%s), so nothing is sent to it", brand.DisplayName, e.Reason)
}
func (e *OffError) Unwrap() error { return ErrOff }

// OffFile is the off switch of a user account (`cloud off`): a file in an engine
// data folder. While it exists, nothing is sent to the cloud.
const OffFile = "cloud-off"

// MachineOff returns the first data folder holding the off switch, or "".
func MachineOff(dirs ...string) string {
	for _, d := range dirs {
		if d == "" {
			continue
		}
		p := filepath.Join(d, OffFile)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// SetMachineOff turns the off switch on (off true) or removes it in dir.
// It needs no running engine and never opens the engine's database.
func SetMachineOff(dir string, off bool) error {
	p := filepath.Join(dir, OffFile)
	if !off {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body := fmt.Sprintf("%s cloud was turned off here on %s with `%s cloud off`.\nWhile this file exists, the engine sends nothing to %s cloud. `%s cloud on` removes it.\n",
		brand.DisplayName, time.Now().UTC().Format(time.RFC3339), brand.BinaryName, brand.DisplayName, brand.BinaryName)
	return os.WriteFile(p, []byte(body), 0o600)
}

// NewTransport is the HTTP transport the cloud link uses: cloud.proxy (or
// the usual proxy variables) and cloud.ca_file. Other callers to the cloud
// (the model provider, the CI/CD check) use it too.
func NewTransport(o Options) (*http.Transport, error) {
	return newTransport(o)
}
