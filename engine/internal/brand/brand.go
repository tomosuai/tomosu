// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package brand holds product naming. Values are injected at build time from
// branding.yaml via -ldflags -X (see the root Makefile). Never hard-code the
// product name elsewhere; read it from here so a rename is a one-step change.
package brand

import "strings"

var (
	// ProductName is the lowercase identifier (e.g. used in config keys).
	ProductName = "tomosu"
	// DisplayName is shown in help text, UI and reports.
	DisplayName = "Tomosu"
	// BinaryName is the CLI command name.
	BinaryName = "tomosu"
	// EnvPrefix prefixes environment variables (e.g. TOMOSU_RULES_DIR).
	EnvPrefix = "TOMOSU_"
	// ConfigDir is the per-user configuration directory.
	ConfigDir = "~/.tomosu"
	// RulesRegistryURL is the placeholder rules registry endpoint.
	RulesRegistryURL = "https://rules.example.invalid"
	// DocsURL is the documentation site.
	DocsURL = "https://tomosu.ai/docs"
	// CloudURL is Tomosu cloud, where PRI is unlocked by signing up with
	// Google or GitHub (placeholder until the real domain exists).
	CloudURL = "https://cloud.example.invalid"
	// AppURL is the GitHub App service (`app serve`) whose token `app run`
	// asks for in GitHub Actions. A placeholder (a host ending in .invalid)
	// means the app is off: `app run` reports in plain mode.
	AppURL = "https://app.example.invalid"
	// ContainerRegistry is where the engine image is published.
	ContainerRegistry = "ghcr.io/tomosuai"
	// Org and Repo name the engine's own source repository (for the GitHub
	// Action reference in generated CI files).
	Org  = "tomosuai"
	Repo = "tomosu"

	// Version and Commit are set by the build.
	Version = "dev"
	Commit  = "unknown"
)

// Attribution is the notice ADDITIONAL-TERMS.md (term 1) requires in the
// Appropriate Legal Notices. Unlike the names above it is not injected at
// build time: it stays in modified versions, whatever they are called.
const Attribution = "Based on Tomosu, by Tomosu AI Inc (https://tomosu.ai)."

// Env returns the full environment variable name for key, e.g. Env("RULES_DIR").
func Env(key string) string { return EnvPrefix + strings.ToUpper(key) }
