package cloudclient

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Store keeps the link's state in <data dir>/cloud: who is signed in, this
// install's id and the salt behind the opaque handles, and the cached scores.
// Everything is mode 0600 in a 0700 folder. Nothing here holds code or names.
type Store struct {
	dir string
	mu  sync.Mutex
}

// OpenStore returns the store under dataDir.
func OpenStore(dataDir string) *Store { return &Store{dir: filepath.Join(dataDir, "cloud")} }

// Session is a signed-in person. The token is only used against CloudURL.
type Session struct {
	CloudURL  string    `json:"cloud_url"`
	Token     string    `json:"token"`
	Email     string    `json:"email"`
	InstallID string    `json:"install_id"`
	SignedIn  time.Time `json:"signed_in"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Identity is this install: a random id the cloud files scores under, and the
// salt that makes handles unguessable and different on every install.
type Identity struct {
	InstallID string `json:"install_id"`
	Salt      []byte `json:"salt"`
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
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// write is atomic: a crash never leaves half a file, and the file is never world-readable.
func (s *Store) write(name string, v any) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, name+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, name))
}

// Identity returns this install's identity, creating it the first time.
func (s *Store) Identity() (Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var id Identity
	if err := s.read("install.json", &id); err == nil && id.InstallID != "" && len(id.Salt) >= 16 {
		return id, nil
	}
	// Missing or unreadable: make a new identity. That only means new handles.
	var idb, salt [16]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return Identity{}, err
	}
	if _, err := rand.Read(salt[:]); err != nil {
		return Identity{}, err
	}
	id = Identity{InstallID: hex.EncodeToString(idb[:]), Salt: salt[:]}
	return id, s.write("install.json", id)
}

// Session returns the signed-in person, or nil.
func (s *Store) Session() *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var se Session
	if err := s.read("session.json", &se); err != nil || se.Token == "" {
		return nil
	}
	return &se
}

// SaveSession records a sign-in.
func (s *Store) SaveSession(se Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("session.json", se)
}

// ClearSession signs out and forgets the cached scores (they belong to that person).
func (s *Store) ClearSession() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range []string{"session.json", "scores.json"} {
		if err := os.Remove(filepath.Join(s.dir, n)); err != nil && !errors.Is(err, fs.ErrNotExist) {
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
	_ = s.read("scores.json", &c)
	return c
}

// SaveScores replaces the cache.
func (s *Store) SaveScores(c ScoreCache) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("scores.json", c)
}
