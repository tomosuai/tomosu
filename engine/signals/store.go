// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package signals

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/state"
)

// Store keeps, in the engine's state database, where the last upload ended
// (so nothing is sent twice and nothing is lost while offline) and the page
// and feature use counted since then. Nothing here leaves the machine
// except through a payload.
type Store struct {
	db  *state.DB
	err error
	mu  sync.Mutex
}

// Cursor is where the last confirmed upload ended.
type Cursor struct {
	LastID int64     `json:"last_id"`
	LastAt time.Time `json:"last_at"`
	// Sent counts uploads confirmed by the cloud or written to the outbox.
	Sent     int       `json:"sent"`
	LastSent time.Time `json:"last_sent,omitempty"`
	LastErr  string    `json:"last_error,omitempty"`
}

// OpenStore opens the store under dataDir.
func OpenStore(dataDir string) *Store {
	s := &Store{}
	s.db, s.err = state.Open(dataDir)
	return s
}

func (s *Store) read(name string, v any) {
	if s.err != nil {
		return
	}
	if b, ok, err := s.db.GetDoc("signals/" + name); err == nil && ok {
		_ = json.Unmarshal(b, v)
	}
}

func (s *Store) write(name string, v any) error {
	if s.err != nil {
		return s.err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.db.PutDoc("signals/"+name, b)
}

// Cursor returns where the last upload ended.
func (s *Store) Cursor() Cursor {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Cursor
	s.read("cursor", &c)
	return c
}

// Advance records a confirmed upload that covered events up to lastID and
// time at, and clears the counted use it carried.
func (s *Store) Advance(lastID int64, at time.Time, usage map[string]int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Cursor
	s.read("cursor", &c)
	if lastID > c.LastID {
		c.LastID = lastID
	}
	if at.After(c.LastAt) {
		c.LastAt = at
	}
	c.Sent++
	c.LastSent, c.LastErr = time.Now().UTC(), ""
	if err := s.write("cursor", c); err != nil {
		return err
	}
	// Take away what was sent; counts made meanwhile stay.
	u := map[string]int{}
	s.read("usage", &u)
	for k, n := range usage {
		if u[k] -= n; u[k] <= 0 {
			delete(u, k)
		}
	}
	return s.write("usage", u)
}

// Skip moves the cursor past events up to lastID and time at, and drops
// every counted use, without counting an upload: while sharing is off,
// nothing recorded is kept for a later upload.
func (s *Store) Skip(lastID int64, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Cursor
	s.read("cursor", &c)
	if lastID > c.LastID {
		c.LastID = lastID
	}
	if at.After(c.LastAt) {
		c.LastAt = at
	}
	if err := s.write("cursor", c); err != nil {
		return err
	}
	return s.write("usage", map[string]int{})
}

// Failed records why the last upload failed.
func (s *Store) Failed(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Cursor
	s.read("cursor", &c)
	c.LastErr = err.Error()
	_ = s.write("cursor", c)
	u := map[string]int{}
	s.read("usage", &u)
	u["err.upload_failed"]++
	_ = s.write("usage", u)
}

// Use counts one use of a page or feature ("page.findings",
// "feature.auto-fix"), a command ("cmd.scan"), an error ("err.scan_failed")
// a teaser step ("teaser.dashboard.opened") or one person's use
// (WhoCounter); other names are ignored.
func (s *Store) Use(name string) {
	if !rePage.MatchString(name) && !reCounter.MatchString(name) && !reWho.MatchString(name) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := map[string]int{}
	s.read("usage", &u)
	u[name]++
	_ = s.write("usage", u)
}

// Usage returns the use counted since the last upload.
func (s *Store) Usage() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := map[string]int{}
	s.read("usage", &u)
	return u
}
