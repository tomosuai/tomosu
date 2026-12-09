// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package registry downloads rule bundles from the rules registry (the
// connected side of an air-gapped install, or any engine with internet
// access) and provides a small directory-backed registry for development and
// tests. The cloud registry serves the same HTTP API.
//
// API:
//
//	GET {base}/v1/channels/{channel}/latest   -> Release (JSON)
//	GET {base}/v1/files/{name}                -> bundle or signature bytes
//
// Pro and dev channels need "Authorization: Bearer <license token>".
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
	"github.com/tomosuai/tomosu/engine/transfer"
)

// Release describes the latest bundle on a channel.
type Release struct {
	Channel      string    `json:"channel"`
	Version      string    `json:"version"`
	CreatedAt    time.Time `json:"created_at"`
	Digest       string    `json:"digest"`
	Name         string    `json:"name"`
	BundleURL    string    `json:"bundle_url"`
	SignatureURL string    `json:"signature_url"`
}

// Errors, mapped to distinct exit codes by the CLI so schedulers can react.
var (
	ErrAuth      = errors.New("registry rejected the license token")
	ErrLicense   = errors.New("license does not allow this channel or has expired")
	ErrNetwork   = errors.New("registry unreachable")
	ErrNotFound  = errors.New("no release on this channel")
	ErrIntegrity = errors.New("downloaded bundle failed verification")
)

// Client talks to a registry.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return safehttp.Guard(&http.Client{Timeout: 2 * time.Minute})
}

func (c *Client) get(ctx context.Context, ref string, max int64) ([]byte, error) {
	raw := c.BaseURL
	if !strings.HasSuffix(raw, "/") {
		raw += "/"
	}
	base, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("registry url: %w", err)
	}
	u, err := base.Parse(ref)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNetwork, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, ErrAuth
	case resp.StatusCode == http.StatusForbidden:
		return nil, ErrLicense
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: %s", ErrNetwork, resp.Status)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("registry: %s", resp.Status)
	}
	b, err := transfer.ReadLimited(resp.Body, max)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNetwork, err)
	}
	return b, nil
}

// Latest returns the newest release on a channel.
func (c *Client) Latest(ctx context.Context, channel string) (*Release, error) {
	b, err := c.get(ctx, "v1/channels/"+url.PathEscape(channel)+"/latest", 1<<20)
	if err != nil {
		return nil, err
	}
	var r Release
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("registry response: %w", err)
	}
	if r.Name == "" || r.Name != filepath.Base(r.Name) {
		return nil, fmt.Errorf("registry response: unsafe bundle name %q", r.Name)
	}
	return &r, nil
}

// PullOptions configure Pull.
type PullOptions struct {
	Channel string
	OutDir  string
	// Keyring, if set, verifies the signature before anything is written,
	// so a bad download never reaches the outbox.
	Keyring bundle.Keyring
	Now     func() time.Time
}

// PullStatus says whether Pull wrote anything.
type PullStatus string

const (
	PullNew      PullStatus = "new"        // a newer bundle was written
	PullUpToDate PullStatus = "up-to-date" // nothing newer; nothing was written
)

// PullResult describes a pull.
type PullResult struct {
	Status   PullStatus `json:"status"`
	Release  *Release   `json:"release"`
	Manifest string     `json:"manifest,omitempty"`
	Files    []string   `json:"files,omitempty"`
}

// state records the last pull per channel so repeated runs are idempotent
// even after the transfer job has moved the files out of the outbox.
type state struct {
	Version string    `json:"version"`
	Digest  string    `json:"digest"`
	At      time.Time `json:"at"`
}

func statePath(dir, channel string) string {
	return filepath.Join(dir, ".last-pull-"+channel+".json")
}

// Pull downloads the latest bundle on a channel into OutDir as a transfer set
// (bundle, signature, manifest written last). It does nothing if that bundle
// was already pulled.
func (c *Client) Pull(ctx context.Context, o PullOptions) (*PullResult, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	rel, err := c.Latest(ctx, o.Channel)
	if err != nil {
		return nil, err
	}
	if s, err := os.ReadFile(statePath(o.OutDir, o.Channel)); err == nil {
		var st state
		if json.Unmarshal(s, &st) == nil && st.Digest == rel.Digest {
			return &PullResult{Status: PullUpToDate, Release: rel}, nil
		}
	}
	data, err := c.get(ctx, rel.BundleURL, 64<<20)
	if err != nil {
		return nil, err
	}
	sigData, err := c.get(ctx, rel.SignatureURL, 64<<10)
	if err != nil {
		return nil, err
	}
	if got := bundle.Digest(data); got != rel.Digest {
		return nil, fmt.Errorf("%w: digest %s, registry said %s", ErrIntegrity, got, rel.Digest)
	}
	var sig bundle.Signature
	if err := json.Unmarshal(sigData, &sig); err != nil {
		return nil, fmt.Errorf("%w: signature: %v", ErrIntegrity, err)
	}
	if o.Keyring != nil {
		if err := bundle.Verify(o.Keyring, data, &sig); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrIntegrity, err)
		}
	}
	b, err := bundle.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	if string(b.Manifest.Channel) != rel.Channel || b.Manifest.Version != rel.Version {
		return nil, fmt.Errorf("%w: bundle is %s %s, registry said %s %s", ErrIntegrity, b.Manifest.Channel, b.Manifest.Version, rel.Channel, rel.Version)
	}
	m := transfer.New(rel.Name, data, sigData, transfer.BundleInfo{
		Channel: rel.Channel, Version: rel.Version, CreatedAt: b.Manifest.CreatedAt, Digest: rel.Digest,
	}, o.Now())
	mp, err := transfer.WriteSet(o.OutDir, rel.Name, data, sigData, m)
	if err != nil {
		return nil, err
	}
	st, _ := json.Marshal(state{Version: rel.Version, Digest: rel.Digest, At: o.Now().UTC()})
	if err := transfer.WriteAtomic(statePath(o.OutDir, o.Channel), st, 0o644); err != nil {
		return nil, err
	}
	return &PullResult{Status: PullNew, Release: rel, Manifest: mp,
		Files: []string{rel.Name, rel.Name + transfer.SignatureSuffix, filepath.Base(mp)}}, nil
}
