// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package registry

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/transfer"
)

// DirHandler serves the registry API from a directory of signed bundles
// (<name>.json + <name>.json.sig, as written by `rules bundle`). The newest
// bundle per channel, by manifest created_at, is "latest". Channels other
// than community require the bearer token. Development and tests only; the
// cloud registry replaces it.
func DirHandler(dir, token string) http.Handler {
	mux := http.NewServeMux()
	authed := func(r *http.Request) bool {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
	}
	mux.HandleFunc("GET /v1/channels/{channel}/latest", func(w http.ResponseWriter, r *http.Request) {
		ch := r.PathValue("channel")
		if ch != string(bundle.ChannelCommunity) && !authed(r) {
			http.Error(w, "license token required", http.StatusUnauthorized)
			return
		}
		rel := latestIn(dir, ch)
		if rel == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rel)
	})
	mux.HandleFunc("GET /v1/files/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if name != filepath.Base(name) || strings.HasPrefix(name, ".") {
			http.NotFound(w, r)
			return
		}
		base := strings.TrimSuffix(name, transfer.SignatureSuffix)
		data, err := os.ReadFile(filepath.Join(dir, base))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		b, err := bundle.Decode(data)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if b.Manifest.Channel != bundle.ChannelCommunity && !authed(r) {
			http.Error(w, "license token required", http.StatusUnauthorized)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, name))
	})
	return mux
}

func latestIn(dir, channel string) *Release {
	ents, _ := os.ReadDir(dir)
	var best *Release
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".json") || strings.HasSuffix(n, transfer.ManifestSuffix) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, n+transfer.SignatureSuffix)); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		b, err := bundle.Decode(data)
		if err != nil || string(b.Manifest.Channel) != channel {
			continue
		}
		if best == nil || b.Manifest.CreatedAt.After(best.CreatedAt) {
			best = &Release{Channel: channel, Version: b.Manifest.Version, CreatedAt: b.Manifest.CreatedAt,
				Digest: bundle.Digest(data), Name: n, BundleURL: "v1/files/" + n, SignatureURL: "v1/files/" + n + transfer.SignatureSuffix}
		}
	}
	return best
}
