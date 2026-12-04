// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package accesskeys keeps the access keys an admin creates in the console
// or with the `keys` command, for scripts, CI and installs that have no
// person signing in. A key is shown once when it is created; only its
// SHA-256 hash is stored, in the engine's state database (table access_keys;
// an access-keys.json from an older version is imported once).
package accesskeys

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/state"
)

// FileName is the file older versions kept the keys in. It is imported once.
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

// Public returns the key without its hash, for listing.
func (k Key) Public() Public {
	return Public{ID: k.ID, Name: k.Name, Prefix: k.Prefix, Created: k.Created, CreatedBy: k.CreatedBy, LastUsed: k.LastUsed}
}

// Store reads and writes the keys. Every call reads the database, so a key
// created or revoked by another process (the `keys` command while the engine
// runs) is seen at once.
type Store struct {
	db  *state.DB
	err error
	mu  sync.Mutex
}

// Open returns the store for a data folder.
func Open(dataDir string) *Store {
	s := &Store{}
	s.db, s.err = state.Open(dataDir)
	if s.err == nil {
		_ = s.db.Import("access_keys", filepath.Join(dataDir, FileName), func(tx *sql.Tx, b []byte) error {
			var ks []Key
			if err := json.Unmarshal(b, &ks); err != nil {
				return err
			}
			for _, k := range ks {
				if err := put(tx, k); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return s
}

// MaxName is the longest key name.
const MaxName = 60

// ErrName is returned for an empty or too long name.
var ErrName = errors.New("give the key a name of 1 to 60 characters, such as CI or installer")

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func put(x execer, k Key) error {
	b, err := json.Marshal(k)
	if err != nil {
		return err
	}
	_, err = x.Exec(`INSERT INTO access_keys(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`, k.ID, string(b))
	return err
}

// all returns the keys in the order they were made.
func (s *Store) all() []Key {
	if s.err != nil {
		return nil
	}
	rows, err := s.db.Query(`SELECT data FROM access_keys ORDER BY rowid`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ks []Key
	for rows.Next() {
		var d string
		var k Key
		if rows.Scan(&d) == nil && json.Unmarshal([]byte(d), &k) == nil {
			ks = append(ks, k)
		}
	}
	return ks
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
	if s.err != nil {
		return "", Public{}, s.err
	}
	secret := "ak_" + random(25)
	k := Key{ID: random(5), Name: name, Prefix: secret[:9], Hash: hash(secret), Created: time.Now().UTC().Truncate(time.Second), CreatedBy: strings.TrimSpace(by)}
	if err := put(s.db, k); err != nil {
		return "", Public{}, err
	}
	return secret, k.Public(), nil
}

// List returns the keys, newest first.
func (s *Store) List() []Public {
	ks := s.all()
	out := make([]Public, 0, len(ks))
	for _, k := range ks {
		out = append(out, k.Public())
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Any says whether at least one key exists.
func (s *Store) Any() bool { return len(s.all()) > 0 }

// Has says whether the key with this id still exists.
func (s *Store) Has(id string) bool {
	for _, k := range s.all() {
		if k.ID == id {
			return true
		}
	}
	return false
}

// Revoke deletes a key by id (or by its exact name when only one key has it).
func (s *Store) Revoke(idOrName string) (Public, bool, error) {
	if s.err != nil {
		return Public{}, false, s.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ks := s.all()
	at := -1
	for i, k := range ks {
		if k.ID == idOrName {
			at = i
		}
	}
	if at < 0 {
		for i, k := range ks {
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
	k := ks[at]
	if _, err := s.db.Exec(`DELETE FROM access_keys WHERE id=?`, k.ID); err != nil {
		return Public{}, false, err
	}
	return k.Public(), true, nil
}

// lastUsedEvery limits how often "last used" is written.
const lastUsedEvery = time.Minute

// Check says whether secret is a current key and records its use.
func (s *Store) Check(secret string) (Public, bool) {
	if !strings.HasPrefix(secret, "ak_") {
		return Public{}, false
	}
	h := hash(secret)
	s.mu.Lock()
	defer s.mu.Unlock()
	ks := s.all()
	for i := range ks {
		if subtle.ConstantTimeCompare([]byte(ks[i].Hash), []byte(h)) == 1 {
			now := time.Now().UTC().Truncate(time.Second)
			if ks[i].LastUsed == nil || now.Sub(*ks[i].LastUsed) >= lastUsedEvery {
				ks[i].LastUsed = &now
				_ = put(s.db, ks[i])
			}
			return ks[i].Public(), true
		}
	}
	return Public{}, false
}
