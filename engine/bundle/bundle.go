// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package bundle builds, signs, verifies and serves rule bundles.
//
// A bundle is a canonical JSON document holding a manifest, categories and
// checks. It is signed with a detached signature over its SHA-256 digest.
// Bundles are data only: they can reference Go analyzers compiled into the
// engine but can never carry executable code.
package bundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tomosuai/tomosu/engine/rules"
)

// Channel is a distribution channel.
type Channel string

const (
	// ChannelCommunity carries tier community checks only.
	ChannelCommunity Channel = "community"
	// ChannelPro carries community and pro checks.
	ChannelPro Channel = "pro"
	// ChannelDev carries everything, including tier unassigned. Development only.
	ChannelDev Channel = "dev"
)

// SchemaVersion of the bundle format.
const SchemaVersion = 1

// LicenseBinding ties a Pro bundle to one license and an expiry.
type LicenseBinding struct {
	LicenseID string    `json:"license_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Manifest describes a bundle.
type Manifest struct {
	SchemaVersion int       `json:"schema_version"`
	Channel       Channel   `json:"channel"`
	Version       string    `json:"version"`
	Previous      string    `json:"previous,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	Checks        int       `json:"checks"`
	// Disabled is the fleet-wide kill switch: checks listed here never run.
	Disabled []string        `json:"disabled,omitempty"`
	License  *LicenseBinding `json:"license,omitempty"`
}

// Bundle is the decoded content.
type Bundle struct {
	Manifest   Manifest         `json:"manifest"`
	Categories []rules.Category `json:"categories"`
	Checks     []rules.Check    `json:"checks"`
}

// BuildOptions control Build.
type BuildOptions struct {
	Channel   Channel
	Version   string
	Previous  string
	Disabled  []string
	License   *LicenseBinding
	CreatedAt time.Time
}

// Build selects the checks for a channel. Retired checks are never shipped.
func Build(set *rules.Set, o BuildOptions) (*Bundle, error) {
	if o.Version == "" {
		return nil, errors.New("bundle version is required")
	}
	if o.Channel == ChannelPro && o.License == nil {
		return nil, errors.New("pro bundles must be bound to a license")
	}
	b := &Bundle{Manifest: Manifest{
		SchemaVersion: SchemaVersion, Channel: o.Channel, Version: o.Version, Previous: o.Previous,
		CreatedAt: o.CreatedAt.UTC().Truncate(time.Second), Disabled: sortedCopy(o.Disabled), License: o.License,
	}}
	used := map[string]bool{}
	for _, c := range set.Sorted() {
		if c.Status == rules.StatusRetired || !include(o.Channel, c.Tier) {
			continue
		}
		cc := *c
		cc.Source = ""
		b.Checks = append(b.Checks, cc)
		used[c.Category] = true
	}
	// Drop pairings that point outside this bundle so a channel never leaks the
	// existence of checks it does not carry.
	ids := map[string]bool{}
	for _, c := range b.Checks {
		ids[c.ID] = true
	}
	for i := range b.Checks {
		var keep []string
		for _, p := range b.Checks[i].PairsWith {
			if ids[p] {
				keep = append(keep, p)
			}
		}
		b.Checks[i].PairsWith = keep
	}
	cats := make([]string, 0, len(used))
	for id := range used {
		cats = append(cats, id)
	}
	sort.Strings(cats)
	for _, id := range cats {
		if c, ok := set.Categories[id]; ok {
			b.Categories = append(b.Categories, c)
		}
	}
	b.Manifest.Checks = len(b.Checks)
	return b, nil
}

func include(ch Channel, t rules.Tier) bool {
	switch ch {
	case ChannelCommunity:
		return t == rules.TierCommunity
	case ChannelPro:
		return t == rules.TierCommunity || t == rules.TierPro
	case ChannelDev:
		return true
	}
	return false
}

// Encode returns the canonical bytes that are signed and distributed.
func (b *Bundle) Encode() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", " ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(b); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Digest is the hex SHA-256 of encoded bundle bytes.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Decode parses bundle bytes (after verification).
func Decode(data []byte) (*Bundle, error) {
	var b Bundle
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("decode bundle: %w", err)
	}
	if b.Manifest.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("unsupported bundle schema %d", b.Manifest.SchemaVersion)
	}
	if b.Manifest.Checks != len(b.Checks) {
		return nil, fmt.Errorf("manifest says %d checks, bundle has %d", b.Manifest.Checks, len(b.Checks))
	}
	return &b, nil
}

func sortedCopy(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}
