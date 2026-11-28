package main

import (
	"io"
	"os"
	"testing"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// TestMain keeps tests off the network: a scan's learning-signals upload on
// exit (sendOnExit) is turned off unless a test turns it back on.
//
// The machine-wide data folder (where `cloud off` writes) is a temporary
// one, so no test reads or changes this computer's own switch, and the
// cloud notices are dropped unless a test captures them.
func TestMain(m *testing.M) {
	os.Setenv(brand.Env("SIGNALS_ON_EXIT"), "0")
	os.Unsetenv("DO_NOT_TRACK")
	machine, err := os.MkdirTemp("", "machine-data-")
	if err != nil {
		panic(err)
	}
	machineDataDir = func() string { return machine }
	noticeOut = io.Discard
	code := m.Run()
	os.RemoveAll(machine)
	os.Exit(code)
}
