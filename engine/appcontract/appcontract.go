// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package appcontract is the one definition of what the GitHub App service
// (`app serve`, engine/appsvc) and the app's workflow (`app run`,
// engine/apprun) say to each other through GitHub: the workflow file the
// service starts, the check run button, the commands and their
// workflow_dispatch inputs, the token steps, and what a finding id and a
// GitHub login look like. Both sides use these names, so they cannot drift.
package appcontract

import (
	"regexp"
	"strings"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// WorkflowFile is the workflow, under .github/workflows/, that the setup
// pull request adds and that buttons and commands start. It follows
// branding.yaml, so a renamed build uses its own.
var WorkflowFile = brand.ProductName + ".yml"

// The check run's one button (GitHub allows three per check run; per-finding
// fixes go through the fix command).
const (
	ActionFixAll            = "fix-all"
	ActionFixAllLabel       = "Fix all"
	ActionFixAllDescription = "Open a pull request with the fixes"
)

// The commands a button or a pull request comment asks the workflow for.
const (
	CommandRescan  = "rescan"
	CommandFix     = "fix"
	CommandExplain = "explain"
)

// Commands are the commands, in the order the usage lists them.
var Commands = []string{CommandFix, CommandExplain, CommandRescan}

// The workflow_dispatch inputs the service sends and app run reads.
const (
	InputCommand     = "command"
	InputPR          = "pr"
	InputFinding     = "finding"
	InputRequestedBy = "requested_by"
)

// FindingAll is the finding input that means every new finding with a
// drop-in fix (fix only).
const FindingAll = "all"

// The steps app run asks the service for a token for.
const (
	StepScan = "scan"
	StepFix  = "fix"
)

var (
	// FindingID is a finding id: "f-" and 12 hex digits (engine/premerge).
	FindingID = regexp.MustCompile(`^f-[0-9a-f]{12}$`)
	// Login is a GitHub login, or an app bot's "name[bot]".
	Login = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})(?:\[bot\])?$`)
)

// ValidFinding says whether id may follow command: one finding id, or for
// fix also FindingAll. id is compared as given (callers lower-case it).
func ValidFinding(command, id string) bool {
	return FindingID.MatchString(id) || (command == CommandFix && id == FindingAll)
}

// KnownCommand says whether name is one of the commands.
func KnownCommand(name string) bool {
	for _, c := range Commands {
		if c == name {
			return true
		}
	}
	return false
}

// ListCommands is the commands joined for a message: "fix, explain or rescan".
func ListCommands() string {
	return strings.Join(Commands[:len(Commands)-1], ", ") + " or " + Commands[len(Commands)-1]
}
