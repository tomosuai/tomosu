// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

//go:build !windows

package main

import (
	"fmt"
	"os"
	"syscall"
)

// reexec replaces this process with a fresh start of the same binary and
// arguments: same process id, so containers and service managers see no
// exit. Listening sockets are closed on exec, so the new start can bind
// the same ports.
func reexec() {
	exe, err := os.Executable()
	if err == nil {
		err = syscall.Exec(exe, os.Args, startEnv)
	}
	fmt.Fprintf(os.Stderr, "restart failed: %v; start the engine again\n", err)
	os.Exit(1)
}
