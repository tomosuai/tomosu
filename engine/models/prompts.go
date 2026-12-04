// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

import (
	"strings"
	"sync"
)

// Pro prompts.
//
// A Pro account's encrypted package from Tomosu cloud can carry Pro system prompts next to the Pro rules. The engine
// opens the package in memory only and installs them here; they replace the open system prompt of one model call, or,
// with {{default}}, wrap it (the open prompt holds the reply format the engine parses, so Pro prompts normally keep it).
// Nothing is set for a free install, so every call is made exactly as before. The text is never written, logged or
// shown: only the prompt sent to the customer's own model provider contains it.

// PromptNames are the model calls a Pro prompt can replace.
var PromptNames = []string{"validate", "draft", "draftbatch", "review"}

var (
	ovMu      sync.RWMutex
	overrides map[string]string
	noticeFn  func()
	noticed   bool
)

// SetPromptOverrides installs the Pro prompts by name (validate, draft, draftbatch, review); nil or an empty map removes
// them. Unknown names and empty texts are ignored. The map is copied.
func SetPromptOverrides(m map[string]string) {
	cp := map[string]string{}
	for _, n := range PromptNames {
		if t, ok := m[n]; ok && strings.TrimSpace(t) != "" {
			cp[n] = t
		}
	}
	ovMu.Lock()
	if len(cp) == 0 {
		overrides = nil
	} else {
		overrides = cp
	}
	ovMu.Unlock()
}

// ProPromptsActive says Pro prompts are installed.
func ProPromptsActive() bool {
	ovMu.RLock()
	defer ovMu.RUnlock()
	return len(overrides) > 0
}

// OnFirstProPrompt registers f to run once, the first time a model call uses a Pro prompt (the engine prints a note).
func OnFirstProPrompt(f func()) {
	ovMu.Lock()
	noticeFn, noticed = f, false
	ovMu.Unlock()
}

// withOverride returns the named Pro prompt when one is installed: its text, with {{default}} replaced by the open
// prompt; otherwise the open prompt unchanged.
func withOverride(name, built string) string {
	ovMu.RLock()
	o, ok := overrides[name]
	ovMu.RUnlock()
	if !ok {
		return built
	}
	ovMu.Lock()
	f := noticeFn
	first := !noticed
	noticed = true
	ovMu.Unlock()
	if first && f != nil {
		f()
	}
	if strings.Contains(o, "{{default}}") {
		return strings.ReplaceAll(o, "{{default}}", built)
	}
	return o
}
