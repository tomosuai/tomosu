// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package bundle

import (
	"errors"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/tomosuai/tomosu/engine/rules"
)

// Active is an immutable, installed bundle plus local overrides.
type Active struct {
	Bundle   *Bundle
	disabled map[string]bool
	checks   map[string]*rules.Check
}

// Version is the installed bundle version.
func (a *Active) Version() string { return a.Bundle.Manifest.Version }

// Enabled reports whether a check is present and not switched off.
func (a *Active) Enabled(id string) bool {
	_, ok := a.checks[id]
	return ok && !a.disabled[id]
}

// Check returns an enabled check.
func (a *Active) Check(id string) (*rules.Check, bool) {
	if !a.Enabled(id) {
		return nil, false
	}
	return a.checks[id], true
}

// Checks returns enabled checks sorted by id.
func (a *Active) Checks() []*rules.Check {
	out := make([]*rules.Check, 0, len(a.checks))
	for id, c := range a.checks {
		if !a.disabled[id] {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Store holds the active bundle and swaps it atomically, so updates, rollbacks
// and kill-switch changes take effect without restarting the engine.
type Store struct {
	mu       sync.Mutex
	cur      atomic.Pointer[Active]
	prev     *Bundle
	disabled map[string]bool // local kill switch, on top of the manifest's list
}

// NewStore returns an empty store.
func NewStore() *Store { return &Store{disabled: map[string]bool{}} }

// Current returns the active bundle (nil before the first Install).
func (s *Store) Current() *Active { return s.cur.Load() }

// Install activates a verified bundle and remembers the previous one for rollback.
func (s *Store) Install(b *Bundle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.cur.Load(); cur != nil {
		s.prev = cur.Bundle
	}
	s.cur.Store(s.build(b))
}

// Rollback reactivates the previously installed bundle.
func (s *Store) Rollback() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prev == nil {
		return errors.New("no previous bundle to roll back to")
	}
	cur := s.cur.Load()
	s.cur.Store(s.build(s.prev))
	s.prev = cur.Bundle
	return nil
}

// Disable switches a single check off immediately.
func (s *Store) Disable(id string) { s.setDisabled(id, true) }

// Enable reverses a local Disable (it cannot override the manifest's kill switch).
func (s *Store) Enable(id string) { s.setDisabled(id, false) }

func (s *Store) setDisabled(id string, off bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if off {
		s.disabled[id] = true
	} else {
		delete(s.disabled, id)
	}
	if cur := s.cur.Load(); cur != nil {
		s.cur.Store(s.build(cur.Bundle))
	}
}

func (s *Store) build(b *Bundle) *Active {
	a := &Active{Bundle: b, disabled: map[string]bool{}, checks: map[string]*rules.Check{}}
	for i := range b.Checks {
		a.checks[b.Checks[i].ID] = &b.Checks[i]
	}
	for _, id := range b.Manifest.Disabled {
		a.disabled[id] = true
	}
	for id := range s.disabled {
		a.disabled[id] = true
	}
	return a
}
