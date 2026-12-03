// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/state"
)

// Store keeps the link's state in the engine's state database: who is signed
// in, this install's id and the salt behind the opaque handles, and the cached
// scores. The database is private to its owner (see package state). Nothing
// here holds code or names. Files an older version kept in <data dir>/cloud are
// imported once.
type Store struct {
	db  *state.DB
	err error
	dir string // the older folder, kept for the one-time import
	mu  sync.Mutex
}

// legacy maps the document names to the files older versions wrote.
var legacy = map[string]string{"install": "install.json", "session": "session.json", "scores": "scores.json"}

// OpenStore returns the store under dataDir.
func OpenStore(dataDir string) *Store {
	s := &Store{dir: filepath.Join(dataDir, "cloud")}
	s.db, s.err = state.Open(dataDir)
	if s.err == nil {
		for name, file := range legacy {
			_ = s.db.ImportDoc("cloud/"+name, filepath.Join(s.dir, file))
		}
	}
	return s
}

// Session is a signed-in person. The token is only used against CloudURL.
type Session struct {
	CloudURL  string    `json:"cloud_url"`
	Token     string    `json:"token"`
	Email     string    `json:"email"`
	InstallID string    `json:"install_id"`
	SignedIn  time.Time `json:"signed_in"`
	ExpiresAt time.Time `json:"expires_at"`
	// Provider is how the person signed up (google, github); Plan the plan
	// the cloud gave the account, "" when the cloud did not say.
	Provider string `json:"provider,omitempty"`
	Plan     string `json:"plan,omitempty"`
	// TeamSalt is the team's secret from the sign-in answer, when the cloud sent one.
	TeamSalt []byte `json:"team_salt,omitempty"`
}

// Identity is this install: a random id the cloud files scores under, and the
// salt that makes handles unguessable and different on every install.
type Identity struct {
	InstallID string `json:"install_id"`
	Salt      []byte `json:"salt"`
	// SignKey is the seed of this install's Ed25519 key, which signs its
	// learning-signals uploads so Tomosu cloud can tell installs apart and
	// reject forged or altered uploads. Only the
	// public half is ever sent.
	SignKey []byte `json:"sign_key,omitempty"`
}

// ScoreCache is the last answer from the cloud, kept for display and offline use.
type ScoreCache struct {
	Scores    []Score   `json:"scores"`
	FetchedAt time.Time `json:"fetched_at"`
	// LastSync is the last successful upload; LastError the last failure.
	LastSync  time.Time `json:"last_sync"`
	LastError string    `json:"last_error,omitempty"`
}

func (s *Store) read(name string, v any) error {
	if s.err != nil {
		return s.err
	}
	b, ok, err := s.db.GetDoc("cloud/" + name)
	if err != nil {
		return err
	}
	if !ok {
		return fs.ErrNotExist
	}
	return json.Unmarshal(b, v)
}

func (s *Store) write(name string, v any) error {
	if s.err != nil {
		return s.err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.db.PutDoc("cloud/"+name, b)
}

// Identity returns this install's identity, creating it the first time.
func (s *Store) Identity() (Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var id Identity
	if err := s.read("install", &id); err == nil && id.InstallID != "" && len(id.Salt) >= 16 {
		if len(id.SignKey) == ed25519.SeedSize {
			return id, nil
		}
		// An install from before signing: keep its id and salt, add a key.
		seed := make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return Identity{}, err
		}
		id.SignKey = seed
		return id, s.write("install", id)
	}
	// Missing or unreadable: make a new identity. That only means new handles.
	var idb, salt [16]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return Identity{}, err
	}
	if _, err := rand.Read(salt[:]); err != nil {
		return Identity{}, err
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return Identity{}, err
	}
	id = Identity{InstallID: hex.EncodeToString(idb[:]), Salt: salt[:], SignKey: seed}
	return id, s.write("install", id)
}

// Session returns the signed-in person, or nil.
func (s *Store) Session() *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var se Session
	if err := s.read("session", &se); err != nil || se.Token == "" {
		return nil
	}
	return &se
}

// SaveSession records a sign-in.
func (s *Store) SaveSession(se Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("session", se)
}

// ClearSession signs out and forgets the cached scores and their history
// (they belong to that person).
func (s *Store) ClearSession() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, n := range []string{"session", "scores", "history"} {
		if err := s.db.DeleteDoc("cloud/" + n); err != nil {
			return err
		}
	}
	return nil
}

// Scores returns the cached scores (empty when there are none).
func (s *Store) Scores() ScoreCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c ScoreCache
	_ = s.read("scores", &c)
	return c
}

// SaveScores replaces the cache.
func (s *Store) SaveScores(c ScoreCache) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("scores", c)
}
