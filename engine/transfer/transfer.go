// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package transfer moves signed rule bundles across an air gap.
//
// The connected side writes a bundle, its signature and a transfer manifest
// into an outbox. The manifest lists every file with its size and SHA-256 and
// is written last, so its presence means the set is complete. Whatever the
// customer uses to cross the gap (a script, a data diode, a USB stick, a
// person) copies the set into the engine's inbox, where the engine checks the
// manifest before it looks at anything else.
//
// The same manifest is used by every path, automated or manual.
package transfer

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SchemaVersion of the transfer manifest.
const SchemaVersion = 1

// ManifestSuffix is appended to the bundle file name to name its manifest.
const ManifestSuffix = ".transfer.json"

// SignatureSuffix is appended to the bundle file name to name its signature.
const SignatureSuffix = ".sig"

// Roles of files in a transfer.
const (
	RoleBundle    = "bundle"
	RoleSignature = "signature"
)

// File is one file in a transfer.
type File struct {
	Name   string `json:"name"`
	Role   string `json:"role"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// BundleInfo repeats the bundle's identity so operators and scripts can read
// it without opening the bundle.
type BundleInfo struct {
	Channel   string    `json:"channel"`
	Version   string    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Digest    string    `json:"digest"`
}

// Manifest describes a complete transfer.
type Manifest struct {
	SchemaVersion int        `json:"schema_version"`
	CreatedAt     time.Time  `json:"created_at"`
	Bundle        BundleInfo `json:"bundle"`
	Files         []File     `json:"files"`
}

// Errors returned by Check.
var (
	ErrIncomplete = errors.New("transfer is incomplete")
	ErrChecksum   = errors.New("transfer checksum mismatch")
	ErrManifest   = errors.New("transfer manifest is invalid")
)

// Sum returns the hex SHA-256 of data.
func Sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// New builds a manifest for a bundle and its signature.
func New(name string, bundleData, sigData []byte, info BundleInfo, now time.Time) *Manifest {
	return &Manifest{
		SchemaVersion: SchemaVersion,
		CreatedAt:     now.UTC(),
		Bundle:        info,
		Files: []File{
			{Name: name, Role: RoleBundle, Size: int64(len(bundleData)), SHA256: Sum(bundleData)},
			{Name: name + SignatureSuffix, Role: RoleSignature, Size: int64(len(sigData)), SHA256: Sum(sigData)},
		},
	}
}

// File returns the entry with the given role.
func (m *Manifest) File(role string) (File, bool) {
	for _, f := range m.Files {
		if f.Role == role {
			return f, true
		}
	}
	return File{}, false
}

// Validate checks the manifest's own shape. File names must be plain names so
// a crafted manifest cannot point outside the inbox.
func (m *Manifest) Validate() error {
	if m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: schema_version %d, want %d", ErrManifest, m.SchemaVersion, SchemaVersion)
	}
	for _, role := range []string{RoleBundle, RoleSignature} {
		if _, ok := m.File(role); !ok {
			return fmt.Errorf("%w: no %s entry", ErrManifest, role)
		}
	}
	for _, f := range m.Files {
		if f.Name == "" || f.Name != filepath.Base(f.Name) || strings.HasPrefix(f.Name, ".") {
			return fmt.Errorf("%w: unsafe file name %q", ErrManifest, f.Name)
		}
		if len(f.SHA256) != 64 {
			return fmt.Errorf("%w: bad sha256 for %s", ErrManifest, f.Name)
		}
	}
	return nil
}

// CheckData verifies bytes against the manifest entry for role.
func (m *Manifest) CheckData(role string, data []byte) error {
	f, ok := m.File(role)
	if !ok {
		return fmt.Errorf("%w: no %s entry", ErrManifest, role)
	}
	if int64(len(data)) != f.Size {
		return fmt.Errorf("%w: %s is %d bytes, manifest says %d", ErrIncomplete, f.Name, len(data), f.Size)
	}
	if Sum(data) != f.SHA256 {
		return fmt.Errorf("%w: %s", ErrChecksum, f.Name)
	}
	return nil
}

// Read loads and validates a manifest file.
func Read(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse decodes and validates manifest bytes.
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrManifest, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Encode returns indented manifest JSON.
func (m *Manifest) Encode() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// WriteSet writes bundle, signature and manifest into dir. Each file is
// written to a temporary name and renamed into place, and the manifest goes
// last, so a reader that waits for the manifest never sees a partial set.
// It returns the manifest path.
func WriteSet(dir, name string, bundleData, sigData []byte, m *Manifest) (string, error) {
	if name != filepath.Base(name) {
		return "", fmt.Errorf("bundle name must be a plain file name: %q", name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := WriteAtomic(filepath.Join(dir, name), bundleData, 0o644); err != nil {
		return "", err
	}
	if err := WriteAtomic(filepath.Join(dir, name+SignatureSuffix), sigData, 0o644); err != nil {
		return "", err
	}
	md, err := m.Encode()
	if err != nil {
		return "", err
	}
	mp := filepath.Join(dir, name+ManifestSuffix)
	return mp, WriteAtomic(mp, md, 0o644)
}

// WriteAtomic writes data to path via a temporary file in the same directory,
// fsyncs it and renames it into place.
func WriteAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	var rb [6]byte
	_, _ = rand.Read(rb[:])
	tmp := filepath.Join(dir, ".tmp-"+hex.EncodeToString(rb[:])+"-"+filepath.Base(path))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// ReadLimited reads at most max bytes from r and fails if there is more.
func ReadLimited(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("input larger than %d bytes", max)
	}
	return b, nil
}
