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

// The events the app service sends to its event sink (`app serve
// --events-url`), and the only keys an event's detail may carry. A sink can
// validate events against these strictly: nothing else is ever sent.
const (
	EventInstallationCreated             = "installation.created"
	EventInstallationDeleted             = "installation.deleted"
	EventInstallationSuspended           = "installation.suspended"
	EventInstallationUnsuspended         = "installation.unsuspended"
	EventInstallationPermissionsAccepted = "installation.permissions_accepted"
	EventRepositoriesAdded               = "repositories.added"
	EventRepositoriesRemoved             = "repositories.removed"
	EventSetupPROpened                   = "setup_pr.opened"
	EventSetupPRSkipped                  = "setup_pr.skipped"
	EventCommandDispatched               = "command.dispatched"
	EventCommandRefused                  = "command.refused"
	EventFixAllDispatched                = "fix_all.dispatched"
	EventTokenIssued                     = "token.issued"
	EventTokenRefused                    = "token.refused"
)

// Events are every event name, in the order the docs list them.
var Events = []string{
	EventInstallationCreated, EventInstallationDeleted, EventInstallationSuspended, EventInstallationUnsuspended,
	EventInstallationPermissionsAccepted, EventRepositoriesAdded, EventRepositoriesRemoved,
	EventSetupPROpened, EventSetupPRSkipped, EventCommandDispatched, EventCommandRefused, EventFixAllDispatched,
	EventTokenIssued, EventTokenRefused,
}

// The keys an event's detail may carry, each optional: the token step
// (StepScan or StepFix), a GitHub event name, a command, a reason code and
// a count.
const (
	DetailStep      = "step"
	DetailEventName = "event_name"
	DetailCommand   = "command"
	DetailReason    = "reason"
	DetailCount     = "count"
)

// DetailKeys are every detail key.
var DetailKeys = []string{DetailStep, DetailEventName, DetailCommand, DetailReason, DetailCount}

// Reason codes: why a setup pull request was skipped, a command refused or
// a token refused. Each is lower_snake_case, at most 40 characters
// (ReasonCode).
const (
	// setup_pr.skipped
	ReasonExists      = "exists"       // the workflow is already on the default branch
	ReasonOpenPR      = "open_pr"      // a setup pull request is already open
	ReasonArchived    = "archived"     // the repository is archived
	ReasonDisabled    = "disabled"     // GitHub has disabled the repository
	ReasonEmpty       = "empty"        // the repository has no commits
	ReasonLimit       = "limit"        // past --setup-pr-limit for one event
	ReasonBranchTaken = "branch_taken" // both setup branch names exist
	ReasonSuspended   = "suspended"    // the installation is suspended (also token.refused)
	ReasonError       = "error"        // GitHub answered with an error

	// command.refused
	ReasonNotWriter        = "not_writer"        // the requester has no write access
	ReasonFork             = "fork"              // a fix for a pull request from a fork (also token.refused: a pull request run from a fork, or whose ref names no pull request)
	ReasonUnknown          = "unknown"           // not a command the app knows
	ReasonWorkflowMissing  = "workflow_missing"  // the workflow is not on the default branch
	ReasonWorkflowOutdated = "workflow_outdated" // the workflow takes no such command
	ReasonBot              = "bot"               // asked by a bot
	ReasonGitHubError      = "github_error"      // GitHub answered with an error (also token.refused)

	// token.refused
	ReasonNotInstalled  = "not_installed"  // the app is not installed on the repository
	ReasonOwnerMismatch = "owner_mismatch" // the repository's owner is not the installation's account
	ReasonRefusedEvent  = "refused_event"  // pull_request_target or workflow_run
	ReasonStepEvent     = "step_event"     // the step may not run from this event
	ReasonNoRepository  = "no_repository"  // the OIDC token names no repository
	ReasonBadRequest    = "bad_request"    // a body that is not JSON, or an unknown step
	ReasonStoreError    = "store_error"    // the installations could not be read
)

// ReasonCode is what a reason, and a GitHub event name in an event's
// detail, looks like.
var ReasonCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
