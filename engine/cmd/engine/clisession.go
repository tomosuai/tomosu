// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Terminal sessions with a running engine. `login github|gitlab|bitbucket
// --engine URL` signs this terminal in to that engine (see engine/ui
// clilogin.go) and keeps the session here, one per engine address, in a file
// only this user can read. Every command that talks to that engine then acts
// as the person, exactly like the console: pull and merge requests opened as
// them, branch scans of the repositories they can read.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

type engineSession struct {
	Session string    `json:"session"`
	CSRF    string    `json:"csrf"`
	Host    string    `json:"host"`
	Login   string    `json:"login"`
	Expires time.Time `json:"expires"`
}

func engineSessionsPath() string {
	return filepath.Join(expandHome(brand.ConfigDir), "engine-sessions.json")
}

// engineKey is how an engine address is filed: no trailing slash, lower case.
func engineKey(base string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(base), "/"))
}

func loadEngineSessions() map[string]engineSession {
	out := map[string]engineSession{}
	b, err := os.ReadFile(engineSessionsPath())
	if err != nil {
		return out
	}
	var f struct {
		Engines map[string]engineSession `json:"engines"`
	}
	if json.Unmarshal(b, &f) == nil && f.Engines != nil {
		for k, v := range f.Engines {
			if v.Expires.IsZero() || time.Now().Before(v.Expires) {
				out[k] = v
			}
		}
	}
	return out
}

func saveEngineSessions(m map[string]engineSession) error {
	p := engineSessionsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(struct {
		Engines map[string]engineSession `json:"engines"`
	}{m}, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func engineSessionFor(base string) (engineSession, bool) {
	s, ok := loadEngineSessions()[engineKey(base)]
	return s, ok && s.Session != ""
}

func putEngineSession(base string, s engineSession) error {
	m := loadEngineSessions()
	m[engineKey(base)] = s
	return saveEngineSessions(m)
}

func dropEngineSession(base string) (engineSession, error) {
	m := loadEngineSessions()
	s, ok := m[engineKey(base)]
	if !ok {
		return engineSession{}, errors.New("this terminal is not signed in to " + base)
	}
	delete(m, engineKey(base))
	return s, saveEngineSessions(m)
}

// engineSessionList is every engine this terminal is signed in to, sorted.
func engineSessionList() []struct {
	Engine string
	engineSession
} {
	m := loadEngineSessions()
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]struct {
		Engine string
		engineSession
	}, 0, len(keys))
	for _, k := range keys {
		out = append(out, struct {
			Engine string
			engineSession
		}{k, m[k]})
	}
	return out
}
