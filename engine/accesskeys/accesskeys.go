// Package accesskeys keeps the access keys an admin creates in the console
// or with the `keys` command, for scripts, CI and installs that have no
// person signing in. A key is shown once when it is created; only its
// SHA-256 hash is stored, in <data-dir>/access-keys.json.
package accesskeys

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// FileName is the store's file inside the data folder.
const FileName = "access-keys.json"

// Key is what is kept about an access key. The secret itself is never kept.
type Key struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Prefix    string     `json:"prefix"`
	Hash      string     `json:"hash"`
	Created   time.Time  `json:"created"`
	CreatedBy string     `json:"created_by"`
	LastUsed  *time.Time `json:"last_used,omitempty"`
}

// Public is a key without its hash, for listing.
type Public struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Prefix    string     `json:"prefix"`
	Created   time.Time  `json:"created"`
	CreatedBy string     `json:"created_by"`
	LastUsed  *time.Time `json:"last_used,omitempty"`
}

func (k Key) Public() Public {
	return Public{ID: k.ID, Name: k.Name, Prefix: k.Prefix, Created: k.Created, CreatedBy: k.CreatedBy, LastUsed: k.LastUsed}
}

// Store reads and writes the keys file. It notices changes made by another
// process (the `keys` command while the engine runs).
type Store struct {
	path string
	mu   sync.Mutex
	keys []Key
	mod  time.Time
	size int64
}

// Open returns the store for a data folder. The file is created on the first
// key.
func Open(dataDir string) *Store { return &Store{path: filepath.Join(dataDir, FileName)} }

// MaxName is the longest key name.
const MaxName = 60

// ErrName is returned for an empty or too long name.
var ErrName = errors.New("give the key a name of 1 to 60 characters, such as CI or installer")

func (s *Store) load() {
	st, err := os.Stat(s.path)
	if err != nil {
		s.keys, s.mod, s.size = nil, time.Time{}, 0
		return
	}
	if st.ModTime().Equal(s.mod) && st.Size() == s.size && s.keys != nil {
		return
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var ks []Key
	if json.Unmarshal(b, &ks) != nil {
		return
	}
	if ks == nil {
		ks = []Key{}
	}
	s.keys, s.mod, s.size = ks, st.ModTime(), st.Size()
}

func (s *Store) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.keys, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	if st, err := os.Stat(s.path); err == nil {
		s.mod, s.size = st.ModTime(), st.Size()
	}
	return nil
}

func hash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func random(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// Create makes a new key and returns its secret, which is never shown again.
func (s *Store) Create(name, by string) (string, Public, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > MaxName || strings.ContainsAny(name, "\r\n\t") {
		return "", Public{}, ErrName
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	secret := "ak_" + random(25)
	k := Key{ID: random(5), Name: name, Prefix: secret[:9], Hash: hash(secret), Created: time.Now().UTC().Truncate(time.Second), CreatedBy: strings.TrimSpace(by)}
	s.keys = append(s.keys, k)
	if err := s.save(); err != nil {
		s.keys = s.keys[:len(s.keys)-1]
		return "", Public{}, err
	}
	return secret, k.Public(), nil
}

// List returns the keys, newest first.
func (s *Store) List() []Public {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	out := make([]Public, 0, len(s.keys))
	for _, k := range s.keys {
		out = append(out, k.Public())
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Any says whether at least one key exists.
func (s *Store) Any() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	return len(s.keys) > 0
}

// Has says whether the key with this id still exists.
func (s *Store) Has(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	for _, k := range s.keys {
		if k.ID == id {
			return true
		}
	}
	return false
}

// Revoke deletes a key by id (or by its exact name when only one key has it).
func (s *Store) Revoke(idOrName string) (Public, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	at := -1
	for i, k := range s.keys {
		if k.ID == idOrName {
			at = i
		}
	}
	if at < 0 {
		for i, k := range s.keys {
			if strings.EqualFold(k.Name, idOrName) {
				if at >= 0 {
					return Public{}, false, errors.New("more than one key is called " + idOrName + "; use its id")
				}
				at = i
			}
		}
	}
	if at < 0 {
		return Public{}, false, nil
	}
	k := s.keys[at]
	s.keys = append(s.keys[:at:at], s.keys[at+1:]...)
	if err := s.save(); err != nil {
		return Public{}, false, err
	}
	return k.Public(), true, nil
}

// lastUsedEvery limits how often "last used" is written to disk.
const lastUsedEvery = time.Minute

// Check says whether secret is a current key and records its use.
func (s *Store) Check(secret string) (Public, bool) {
	if !strings.HasPrefix(secret, "ak_") {
		return Public{}, false
	}
	h := hash(secret)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	for i := range s.keys {
		if subtle.ConstantTimeCompare([]byte(s.keys[i].Hash), []byte(h)) == 1 {
			now := time.Now().UTC().Truncate(time.Second)
			if s.keys[i].LastUsed == nil || now.Sub(*s.keys[i].LastUsed) >= lastUsedEvery {
				s.keys[i].LastUsed = &now
				_ = s.save()
			}
			return s.keys[i].Public(), true
		}
	}
	return Public{}, false
}
