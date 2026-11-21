package main

import (
	"os"
	"testing"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// TestMain keeps tests off the network: a scan's learning-signals upload on
// exit (sendOnExit) is turned off unless a test turns it back on.
func TestMain(m *testing.M) {
	os.Setenv(brand.Env("SIGNALS_ON_EXIT"), "0")
	os.Exit(m.Run())
}
