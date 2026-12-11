// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package indexpack packages a code index for delivery: the index JSON is
// gzip-compressed and described by a small manifest holding the
// repository, commit, counts and the SHA-256 of the compressed bytes, and
// optionally a detached signature made with the customer's own key. The
// engine checks the digest (and the signature, when a keyring is
// configured) before loading, so a truncated, corrupted or swapped upload is
// rejected instead of linked against.
//
// A package is two files with a shared stem:
//
//	<stem>.json.gz         the index
//	<stem>.manifest.json   its manifest
//
// Plain code-index.json files written by older versions still load.
// Indexes hold code facts, never source code.
package indexpack

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/safepath"
)

const (
	// Schema is the manifest format version.
	Schema = 1
	// Kind identifies a code-index manifest.
	Kind = "code-index"
	// DataExt and ManifestExt are the package file suffixes.
	DataExt     = ".json.gz"
	ManifestExt = ".manifest.json"
	// MaxIndexBytes is the most an index may ever be, decompressed. The
	// limit in force is smaller and configurable: see MaxBytes.
	MaxIndexBytes = 2 << 30
	// DefaultMaxBytes is the default limit on an index's size, compressed
	// or decompressed (run.index_max_mb: 256).
	DefaultMaxBytes = 256 << 20
	// MaxFiles and MaxSites cap an index's structure, whatever its size.
	MaxFiles = 1_000_000
	MaxSites = 10_000_000
)

// maxBytes is the limit in force (review C2): a corrupt or hostile index
// cannot exhaust a small container's memory. Raise it for very large
// repositories with run.index_max_mb.
var maxBytes atomic.Int64

func init() { maxBytes.Store(DefaultMaxBytes) }

// SetMaxBytes sets the size limit; n <= 0 restores the default, and the
// limit never exceeds MaxIndexBytes.
func SetMaxBytes(n int64) {
	switch {
	case n <= 0:
		n = DefaultMaxBytes
	case n > MaxIndexBytes:
		n = MaxIndexBytes
	}
	maxBytes.Store(n)
}

// MaxBytes is the size limit in force.
func MaxBytes() int64 { return maxBytes.Load() }

// loadSlots bounds how many indexes are decompressed and decoded at once,
// so several large ones arriving together cannot add up.
var loadSlots = make(chan struct{}, 2)

// Manifest describes one packaged index.
type Manifest struct {
	Schema      int      `json:"schema"`
	Kind        string   `json:"kind"`
	IndexSchema int      `json:"index_schema"`
	Repo        string   `json:"repo,omitempty"`
	Commit      string   `json:"commit,omitempty"`
	Version     string   `json:"version,omitempty"`
	Services    []string `json:"services,omitempty"`
	Languages   []string `json:"languages,omitempty"`
	Files       int      `json:"files"`
	Sites       int      `json:"sites"`
	Created     string   `json:"created"`
	Generator   string   `json:"generator,omitempty"`
	Data        Data     `json:"data"`
	// Signature signs the compressed data (its digest equals Data.SHA256).
	Signature *bundle.Signature `json:"signature,omitempty"`
}

// Data describes the compressed index file.
type Data struct {
	Name             string `json:"name"`
	Encoding         string `json:"encoding"`
	Size             int64  `json:"size"`
	SHA256           string `json:"sha256"`
	UncompressedSize int64  `json:"uncompressed_size"`
}

// Errors reading a code-index package: data that differs from its manifest
// digest, a missing signature where one is required, and a schema this engine
// cannot read.
var (
	ErrDigest   = errors.New("index data does not match its manifest digest")
	ErrUnsigned = errors.New("index is not signed and signatures are required")
	ErrSchema   = errors.New("index schema is not readable by this engine")
	stemUnsafe  = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// Stem returns the file stem for an index: repository name and short
// commit, safe as a file name and stable for the same commit, so pushing the
// same commit twice overwrites rather than duplicates.
func Stem(idx *indexer.Index) string {
	r := strings.TrimSuffix(strings.TrimSpace(idx.Repo), ".git")
	parts := strings.FieldsFunc(r, func(c rune) bool { return c == '/' || c == ':' || c == '\\' })
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	repo := strings.Trim(stemUnsafe.ReplaceAllString(strings.Join(parts, "-"), "-"), "-.")
	if repo == "" {
		repo = "index"
	}
	commit := stemUnsafe.ReplaceAllString(idx.Commit, "")
	if len(commit) > 12 {
		commit = commit[:12]
	}
	if commit == "" {
		commit = "worktree"
	}
	return repo + "@" + commit
}

// Pack compresses an index and describes it. signer may be nil.
func Pack(idx *indexer.Index, signer bundle.Signer, generator string, now time.Time) ([]byte, *Manifest, error) {
	raw, err := json.Marshal(idx)
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	// A fixed header (no name, zero time) makes the bytes depend only on
	// the index, so the digest is stable across rebuilds of one commit.
	zw.Header = gzip.Header{OS: 255}
	if _, err := zw.Write(raw); err != nil {
		return nil, nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, nil, err
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	langs := map[string]bool{}
	sites := 0
	for _, f := range idx.Files {
		langs[f.Language] = true
		sites += len(f.Sites)
	}
	var ls []string
	for l := range langs {
		ls = append(ls, l)
	}
	sort.Strings(ls)
	stem := Stem(idx)
	m := &Manifest{
		Schema: Schema, Kind: Kind, IndexSchema: idx.SchemaVersion,
		Repo: idx.Repo, Commit: idx.Commit, Version: idx.Version, Services: idx.Services,
		Languages: ls, Files: len(idx.Files), Sites: sites,
		Created: now.UTC().Format(time.RFC3339), Generator: generator,
		Data: Data{Name: stem + DataExt, Encoding: "gzip", Size: int64(len(data)),
			SHA256: hex.EncodeToString(sum[:]), UncompressedSize: int64(len(raw))},
	}
	if signer != nil {
		sig, err := bundle.Sign(signer, data)
		if err != nil {
			return nil, nil, fmt.Errorf("sign index: %w", err)
		}
		m.Signature = sig
	}
	return data, m, nil
}

// Write packs idx into dir and returns the manifest path. The data file is
// written before the manifest, each atomically, so a reader that sees the
// manifest always finds complete data.
func Write(dir string, idx *indexer.Index, signer bundle.Signer, generator string, now time.Time) (string, *Manifest, error) {
	data, m, err := Pack(idx, signer, generator, now)
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}
	if err := writeAtomic(filepath.Join(dir, m.Data.Name), data); err != nil {
		return "", nil, err
	}
	mb, err := m.Encode()
	if err != nil {
		return "", nil, err
	}
	mp := filepath.Join(dir, strings.TrimSuffix(m.Data.Name, DataExt)+ManifestExt)
	if err := writeAtomic(mp, mb); err != nil {
		return "", nil, err
	}
	return mp, m, nil
}

// Encode returns the manifest as indented JSON.
func (m *Manifest) Encode() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseManifest reads and validates manifest bytes.
func ParseManifest(b []byte) (*Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("not an index manifest: %w", err)
	}
	if m.Kind != Kind || m.Schema != Schema {
		return nil, fmt.Errorf("not an index manifest (kind %q, schema %d)", m.Kind, m.Schema)
	}
	if m.Data.Name == "" || filepath.Base(m.Data.Name) != m.Data.Name || !strings.HasSuffix(m.Data.Name, DataExt) {
		return nil, fmt.Errorf("index manifest names an unsafe data file %q", m.Data.Name)
	}
	if len(m.Data.SHA256) != 64 {
		return nil, errors.New("index manifest has no data digest")
	}
	return &m, nil
}

// Options control verification on load.
type Options struct {
	// Keyring verifies signatures. With RequireSigned, an unsigned or
	// badly signed package is rejected; without it, a signature that is
	// present is still checked when the keyring is non-empty.
	Keyring       bundle.Keyring
	RequireSigned bool
}

// IsManifest reports whether a path names an index manifest.
func IsManifest(p string) bool { return strings.HasSuffix(p, ManifestExt) }

// IsIndexFile reports whether a path is something Load accepts: a manifest,
// a compressed index or a plain JSON index.
func IsIndexFile(p string) bool {
	base := filepath.Base(p)
	if strings.HasPrefix(base, ".") {
		return false
	}
	return IsManifest(p) || strings.HasSuffix(p, DataExt) || strings.HasSuffix(p, ".json")
}

// Load reads an index from a manifest, a compressed index (verified against
// its sibling manifest when there is one) or a plain JSON index.
func Load(p string, opts Options) (*indexer.Index, *Manifest, error) {
	switch {
	case IsManifest(p):
		mb, err := os.ReadFile(p)
		if err != nil {
			return nil, nil, err
		}
		m, err := ParseManifest(mb)
		if err != nil {
			return nil, nil, err
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(p), m.Data.Name))
		if err != nil {
			return nil, m, fmt.Errorf("index data for %s: %w", filepath.Base(p), err)
		}
		idx, err := Open(data, m, opts)
		return idx, m, err
	case strings.HasSuffix(p, DataExt):
		mp := strings.TrimSuffix(p, DataExt) + ManifestExt
		if _, err := os.Stat(mp); err == nil {
			return Load(mp, opts)
		}
		if opts.RequireSigned {
			return nil, nil, ErrUnsigned
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, nil, err
		}
		raw, err := gunzip(data)
		if err != nil {
			return nil, nil, err
		}
		idx, err := decode(raw)
		return idx, nil, err
	default:
		if opts.RequireSigned {
			return nil, nil, ErrUnsigned
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, nil, err
		}
		idx, err := decode(raw)
		return idx, nil, err
	}
}

// Open verifies compressed index bytes against their manifest and decodes
// them.
func Open(data []byte, m *Manifest, opts Options) (*indexer.Index, error) {
	if lim := MaxBytes(); int64(len(data)) > lim || m.Data.UncompressedSize > lim {
		return nil, tooLarge(lim)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != m.Data.SHA256 || int64(len(data)) != m.Data.Size {
		return nil, ErrDigest
	}
	if m.Signature != nil && m.Signature.Digest != m.Data.SHA256 {
		return nil, bundle.ErrDigestMismatch
	}
	switch {
	case m.Signature == nil && opts.RequireSigned:
		return nil, ErrUnsigned
	case m.Signature != nil && (len(opts.Keyring) > 0 || opts.RequireSigned):
		if err := bundle.Verify(opts.Keyring, data, m.Signature); err != nil {
			return nil, err
		}
	}
	loadSlots <- struct{}{}
	defer func() { <-loadSlots }()
	raw, err := gunzip(data)
	if err != nil {
		return nil, err
	}
	if m.Data.UncompressedSize > 0 && int64(len(raw)) != m.Data.UncompressedSize {
		return nil, ErrDigest
	}
	idx, err := decode(raw)
	if err != nil {
		return nil, err
	}
	if idx.Repo != m.Repo || idx.Commit != m.Commit {
		return nil, fmt.Errorf("index is for %s@%s but its manifest says %s@%s", idx.Repo, idx.Commit, m.Repo, m.Commit)
	}
	return idx, nil
}

func gunzip(data []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("not a gzip index: %w", err)
	}
	defer zr.Close()
	lim := MaxBytes()
	raw, err := io.ReadAll(io.LimitReader(zr, lim+1))
	if err != nil {
		return nil, fmt.Errorf("corrupt index: %w", err)
	}
	if int64(len(raw)) > lim {
		return nil, tooLarge(lim)
	}
	return raw, nil
}

func tooLarge(lim int64) error {
	return fmt.Errorf("index is larger than %d MB; raise run.index_max_mb if your repository really is this large", lim>>20)
}

func decode(raw []byte) (*indexer.Index, error) {
	var idx indexer.Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("not a code index: %w", err)
	}
	if idx.SchemaVersion != indexer.SchemaVersion {
		return nil, fmt.Errorf("%w: index schema %d, engine reads %d; rebuild it", ErrSchema, idx.SchemaVersion, indexer.SchemaVersion)
	}
	if err := Check(&idx); err != nil {
		return nil, err
	}
	return &idx, nil
}

// Check refuses an index whose structure is too big or whose file paths
// could leave the repository (review C2, C3): every path must be relative,
// slash-separated and stay inside the repository root.
func Check(idx *indexer.Index) error {
	if len(idx.Files) > MaxFiles {
		return fmt.Errorf("index lists %d files, more than %d", len(idx.Files), MaxFiles)
	}
	sites := 0
	for _, f := range idx.Files {
		if !SafePath(f.Path) {
			return fmt.Errorf("index has an unsafe file path %q", f.Path)
		}
		sites += len(f.Sites)
		if sites > MaxSites {
			return fmt.Errorf("index has more than %d sites", MaxSites)
		}
	}
	for _, sk := range idx.Skipped {
		if !SafePath(sk.Path) {
			return fmt.Errorf("index has an unsafe skipped path %q", sk.Path)
		}
	}
	return nil
}

// SafePath says whether p is a relative, slash-separated path that stays
// inside the directory it is joined to (see package safepath).
func SafePath(p string) bool { return safepath.Valid(p) }

func writeAtomic(p string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), p)
}
