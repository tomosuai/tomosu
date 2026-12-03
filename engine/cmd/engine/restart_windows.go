// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
)

// reexec starts the engine again as a new process and exits this one
// (Windows has no exec).
func reexec() {
	exe, err := os.Executable()
	if err == nil {
		cmd := exec.Command(exe, os.Args[1:]...)
		cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = startEnv, os.Stdin, os.Stdout, os.Stderr
		err = cmd.Start()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "restart failed: %v; start the engine again\n", err)
		os.Exit(1)
	}
	os.Exit(0)
}
