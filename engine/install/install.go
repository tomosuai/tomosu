// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package install loads rule bundles into an engine's data directory.
//
// It is the single implementation behind every way a bundle can arrive:
// `rules import` typed by hand, the inbox watcher fed by a script, and the
// upload page of the local UI. All of them call Installer.Import, so they
// share verification, checksums, the no-downgrade rule, reject handling and
// status reporting.
//
// Layout under <data-dir>/rules:
//
//	active/bundle.json(.sig)    the installed bundle
//	previous/bundle.json(.sig)  the one before it, for rollback
//	status.json                 what is installed and the last attempts
package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/transfer"
)

// MaxBundleBytes caps any bundle accepted by any path.
const MaxBundleBytes = 64 << 20

// MaxSignatureBytes caps a signature file.
const MaxSignatureBytes = 64 << 10

// Outcome of an import attempt.
type Outcome string

const (
	// Installed means the bundle is now active.
	Installed Outcome = "installed"
	// AlreadyCurrent means this exact bundle was already active.
	AlreadyCurrent Outcome = "already-current"
	// Rejected means the bundle failed a check and nothing changed.
	Rejected Outcome = "rejected"
	// Pending means an inbox transfer is still arriving; it is retried.
	Pending Outcome = "pending"
)

// Result describes one import attempt.
type Result struct {
	Outcome   Outcome   `json:"outcome"`
	Source    string    `json:"source"`
	Name      string    `json:"name,omitempty"`
	Channel   string    `json:"channel,omitempty"`
	Version   string    `json:"version,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	Checks    int       `json:"checks,omitempty"`
	Digest    string    `json:"digest,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	At        time.Time `json:"at"`
}

// Active describes the installed bundle.
type Active struct {
	Channel     string    `json:"channel"`
	Version     string    `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
	Checks      int       `json:"checks"`
	Digest      string    `json:"digest"`
	KeyID       string    `json:"key_id"`
	InstalledAt time.Time `json:"installed_at"`
	Source      string    `json:"source"`
	// LicenseExpiresAt is set for Pro bundles.
	LicenseExpiresAt *time.Time `json:"license_expires_at,omitempty"`
}

// Status is persisted to status.json and shown by `rules status`, `doctor`
// and the local UI.
type Status struct {
	Active   *Active  `json:"active,omitempty"`
	Previous *Active  `json:"previous,omitempty"`
	Attempts []Result `json:"attempts"` // newest first
}

// LastAttempt returns the newest attempt, if any.
func (s *Status) LastAttempt() *Result {
	if len(s.Attempts) == 0 {
		return nil
	}
	return &s.Attempts[0]
}

const keepAttempts = 20

// Config configures an Installer.
type Config struct {
	DataDir string
	Keyring bundle.Keyring
	// LicenseID is required to accept Pro bundles.
	LicenseID string
	// AllowDowngrade accepts a bundle older than the active one on the same
	// channel. Off by default so a stale or replayed bundle cannot roll back
	// precision fixes.
	AllowDowngrade bool
	// OnInstall, if set, receives every newly active bundle so a running
	// engine can hot-swap it (bundle.Store.Install). Called after the files
	// are on disk.
	OnInstall func(*bundle.Bundle)
	Now       func() time.Time
}

// Installer installs bundles. Safe for concurrent use; a lock file also
// serializes installs across processes sharing a data directory.
type Installer struct {
	cfg Config
	mu  sync.Mutex
}

// New returns an Installer.
func New(cfg Config) (*Installer, error) {
	if cfg.DataDir == "" {
		return nil, errors.New("data directory is required")
	}
	if len(cfg.Keyring) == 0 {
		return nil, errors.New("at least one trusted public key is required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "rules"), 0o755); err != nil {
		return nil, err
	}
	return &Installer{cfg: cfg}, nil
}

func (i *Installer) dir(p ...string) string {
	return filepath.Join(append([]string{i.cfg.DataDir, "rules"}, p...)...)
}

// Input is what every path hands to Import.
type Input struct {
	Name      string // file name, for messages
	Bundle    []byte
	Signature []byte
	// Manifest is the transfer manifest. Optional for manual imports; the
	// inbox watcher always supplies it.
	Manifest []byte
	Source   string // "cli", "inbox", "ui", ...
}

// Import verifies and installs a bundle. A bundle that fails any check is
// reported as Rejected with a reason; the returned error is only for local
// failures such as an unwritable disk.
func (i *Installer) Import(in Input) (Result, error) {
	now := i.cfg.Now().UTC()
	res := Result{Source: in.Source, Name: in.Name, At: now}
	reject := func(format string, a ...any) (Result, error) {
		res.Outcome = Rejected
		res.Reason = fmt.Sprintf(format, a...)
		return res, i.record(res)
	}

	if len(in.Bundle) == 0 {
		return reject("bundle is empty")
	}
	if len(in.Bundle) > MaxBundleBytes {
		return reject("bundle is larger than %d bytes", MaxBundleBytes)
	}
	if len(in.Signature) == 0 {
		return reject("signature is missing (expected %s%s next to the bundle)", in.Name, transfer.SignatureSuffix)
	}
	if len(in.Signature) > MaxSignatureBytes {
		return reject("signature is larger than %d bytes", MaxSignatureBytes)
	}
	var man *transfer.Manifest
	if len(in.Manifest) > 0 {
		m, err := transfer.Parse(in.Manifest)
		if err != nil {
			return reject("%v", err)
		}
		if err := m.CheckData(transfer.RoleBundle, in.Bundle); err != nil {
			return reject("%v", err)
		}
		if err := m.CheckData(transfer.RoleSignature, in.Signature); err != nil {
			return reject("%v", err)
		}
		man = m
	}
	var sig bundle.Signature
	if err := json.Unmarshal(in.Signature, &sig); err != nil {
		return reject("signature file is not valid: %v", err)
	}
	b, err := bundle.VerifyAndDecode(i.cfg.Keyring, in.Bundle, &sig, i.cfg.LicenseID, now)
	if err != nil {
		return reject("%v", err)
	}
	m := b.Manifest
	res.Channel, res.Version, res.CreatedAt, res.Checks = string(m.Channel), m.Version, m.CreatedAt, len(b.Checks)
	res.Digest = bundle.Digest(in.Bundle)
	if man != nil && (man.Bundle.Channel != string(m.Channel) || man.Bundle.Version != m.Version || man.Bundle.Digest != res.Digest) {
		return reject("transfer manifest describes %s %s but the bundle is %s %s", man.Bundle.Channel, man.Bundle.Version, m.Channel, m.Version)
	}

	i.mu.Lock()
	defer i.mu.Unlock()
	unlock, err := i.lock()
	if err != nil {
		return res, err
	}
	defer unlock()

	st, err := i.readStatus()
	if err != nil {
		return res, err
	}
	if a := st.Active; a != nil {
		if a.Digest == res.Digest {
			res.Outcome = AlreadyCurrent
			res.Reason = "this bundle is already active"
			return res, i.writeStatusWith(st, res)
		}
		if a.Channel == string(m.Channel) && m.CreatedAt.Before(a.CreatedAt) && !i.cfg.AllowDowngrade {
			res.Outcome = Rejected
			res.Reason = fmt.Sprintf("downgrade refused: %s was created %s, before the active %s (%s); use --allow-downgrade or rules rollback",
				m.Version, m.CreatedAt.Format(time.RFC3339), a.Version, a.CreatedAt.Format(time.RFC3339))
			return res, i.writeStatusWith(st, res)
		}
	}

	if err := i.swapIn(in.Bundle, in.Signature); err != nil {
		return res, err
	}
	act := &Active{Channel: string(m.Channel), Version: m.Version, CreatedAt: m.CreatedAt, Checks: len(b.Checks),
		Digest: res.Digest, KeyID: sig.KeyID, InstalledAt: now, Source: in.Source}
	if m.License != nil {
		t := m.License.ExpiresAt
		act.LicenseExpiresAt = &t
	}
	st.Previous, st.Active = st.Active, act
	res.Outcome = Installed
	if err := i.writeStatusWith(st, res); err != nil {
		return res, err
	}
	if i.cfg.OnInstall != nil {
		i.cfg.OnInstall(b)
	}
	return res, nil
}

// swapIn writes the new bundle to a staging directory, then rotates
// active -> previous and staging -> active with renames.
func (i *Installer) swapIn(data, sig []byte) error {
	staging := i.dir(".staging")
	os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	if err := transfer.WriteAtomic(filepath.Join(staging, "bundle.json"), data, 0o644); err != nil {
		return err
	}
	if err := transfer.WriteAtomic(filepath.Join(staging, "bundle.json.sig"), sig, 0o644); err != nil {
		return err
	}
	return i.rotate(staging)
}

func (i *Installer) rotate(newActive string) error {
	act, prev := i.dir("active"), i.dir("previous")
	if _, err := os.Stat(act); err == nil {
		if err := os.RemoveAll(prev); err != nil {
			return err
		}
		if err := os.Rename(act, prev); err != nil {
			return err
		}
	}
	return os.Rename(newActive, act)
}

// ImportFiles reads a bundle, its signature (<bundle>.sig) and, if present,
// its transfer manifest (<bundle>.transfer.json), then calls Import. path may
// name the bundle or the transfer manifest.
func (i *Installer) ImportFiles(path, source string) (Result, error) {
	in, err := ReadInput(path, source)
	if err != nil {
		res := Result{Outcome: Rejected, Source: source, Name: filepath.Base(path), Reason: err.Error(), At: i.cfg.Now().UTC()}
		return res, i.record(res)
	}
	return i.Import(in)
}

// ReadInput loads the files for path into an Input.
func ReadInput(path, source string) (Input, error) {
	bundlePath := path
	var manifest []byte
	if strings.HasSuffix(path, transfer.ManifestSuffix) {
		data, err := os.ReadFile(path)
		if err != nil {
			return Input{}, err
		}
		m, err := transfer.Parse(data)
		if err != nil {
			return Input{}, err
		}
		f, _ := m.File(transfer.RoleBundle)
		bundlePath = filepath.Join(filepath.Dir(path), f.Name)
		manifest = data
	} else if data, err := os.ReadFile(path + transfer.ManifestSuffix); err == nil {
		manifest = data
	}
	in := Input{Name: filepath.Base(bundlePath), Manifest: manifest, Source: source}
	var err error
	if in.Bundle, err = readCapped(bundlePath, MaxBundleBytes); err != nil {
		return Input{}, err
	}
	sigPath := bundlePath + transfer.SignatureSuffix
	if len(manifest) > 0 {
		if m, err := transfer.Parse(manifest); err == nil {
			f, _ := m.File(transfer.RoleSignature)
			sigPath = filepath.Join(filepath.Dir(bundlePath), f.Name)
		}
	}
	if in.Signature, err = readCapped(sigPath, MaxSignatureBytes); err != nil {
		return Input{}, fmt.Errorf("signature: %w", err)
	}
	return in, nil
}

func readCapped(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return transfer.ReadLimited(f, max)
}

// Rollback makes the previous bundle active again. The previous bundle is
// verified again first (a Pro license may have expired since).
func (i *Installer) Rollback(source string) (Result, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	unlock, err := i.lock()
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	now := i.cfg.Now().UTC()
	res := Result{Source: source, At: now, Name: "rollback"}
	st, err := i.readStatus()
	if err != nil {
		return res, err
	}
	if st.Previous == nil {
		res.Outcome, res.Reason = Rejected, "no previous bundle to roll back to"
		return res, i.writeStatusWith(st, res)
	}
	b, _, err := i.loadDir(i.dir("previous"), now)
	if err != nil {
		res.Outcome, res.Reason = Rejected, "previous bundle no longer verifies: "+err.Error()
		return res, i.writeStatusWith(st, res)
	}
	tmp := i.dir(".rollback")
	os.RemoveAll(tmp)
	if err := os.Rename(i.dir("previous"), tmp); err != nil {
		return res, err
	}
	if err := i.rotate(tmp); err != nil {
		return res, err
	}
	st.Active, st.Previous = st.Previous, st.Active
	st.Active.InstalledAt, st.Active.Source = now, source
	res.Outcome = Installed
	res.Channel, res.Version, res.CreatedAt, res.Checks, res.Digest = st.Active.Channel, st.Active.Version, st.Active.CreatedAt, st.Active.Checks, st.Active.Digest
	if err := i.writeStatusWith(st, res); err != nil {
		return res, err
	}
	if i.cfg.OnInstall != nil {
		i.cfg.OnInstall(b)
	}
	return res, nil
}

// LoadActive verifies and returns the installed bundle, for engine start-up.
// It returns (nil, nil) when nothing is installed.
func (i *Installer) LoadActive() (*bundle.Bundle, error) {
	if _, err := os.Stat(i.dir("active", "bundle.json")); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	b, _, err := i.loadDir(i.dir("active"), i.cfg.Now())
	return b, err
}

func (i *Installer) loadDir(dir string, now time.Time) (*bundle.Bundle, *bundle.Signature, error) {
	data, err := os.ReadFile(filepath.Join(dir, "bundle.json"))
	if err != nil {
		return nil, nil, err
	}
	sig, err := bundle.ReadSignature(filepath.Join(dir, "bundle.json.sig"))
	if err != nil {
		return nil, nil, err
	}
	b, err := bundle.VerifyAndDecode(i.cfg.Keyring, data, sig, i.cfg.LicenseID, now)
	return b, sig, err
}

// Status returns the persisted status.
func (i *Installer) Status() (*Status, error) { return i.readStatus() }

// ReadStatus reads status.json from a data directory without needing keys.
func ReadStatus(dataDir string) (*Status, error) {
	return readStatusFile(filepath.Join(dataDir, "rules", "status.json"))
}

func (i *Installer) readStatus() (*Status, error) { return readStatusFile(i.dir("status.json")) }

func readStatusFile(p string) (*Status, error) {
	st := &Status{Attempts: []Result{}}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("status file %s: %w", p, err)
	}
	return st, nil
}

// record appends an attempt to the status file under the locks.
func (i *Installer) record(res Result) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	unlock, err := i.lock()
	if err != nil {
		return err
	}
	defer unlock()
	st, err := i.readStatus()
	if err != nil {
		return err
	}
	return i.writeStatusWith(st, res)
}

func (i *Installer) writeStatusWith(st *Status, res Result) error {
	st.Attempts = append([]Result{res}, st.Attempts...)
	if len(st.Attempts) > keepAttempts {
		st.Attempts = st.Attempts[:keepAttempts]
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return transfer.WriteAtomic(i.dir("status.json"), append(data, '\n'), 0o644)
}

// lock takes an exclusive lock file so two processes (say, a cron-driven
// `rules import` and a running engine's watcher) never interleave installs.
// A lock older than staleLock is treated as left behind by a crashed process.
func (i *Installer) lock() (func(), error) {
	p := i.dir(".lock")
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { os.Remove(p) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > staleLock {
			os.Remove(p)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("rules directory is locked by another process (%s)", p)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

var (
	lockWait  = 30 * time.Second
	staleLock = 5 * time.Minute
)
