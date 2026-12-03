// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"runtime"
	"strings"
)

// The engine id names one engine on one computer in the learning signals: the system key says which
// computer, the engine id says which folder the engine was started from. The same computer and folder always give the
// same id; another folder on the same computer gives another one, and the same folder on another computer gives
// another one too (the system key differs). It is a one-way hash of the system key and the folder's absolute path, so
// the path is never sent and cannot be recovered from it, and nothing is stored: it is worked out each time.
// Moving or renaming the folder gives a new engine id. Like the system key it is a label, not a credential.

const engineIDLabel = "tomosu engine id v1"

// EngineID returns the engine id for the engine started from dir on the computer named by systemKey. An empty
// systemKey or dir gives "" (nothing to name).
func EngineID(systemKey, dir string) string {
	return engineIDFor(runtime.GOOS, systemKey, dir)
}

func engineIDFor(goos, systemKey, dir string) string {
	d := canonicalDir(goos, dir)
	if systemKey == "" || d == "" {
		return ""
	}
	m := hmac.New(sha256.New, []byte(engineIDLabel))
	m.Write([]byte(systemKey))
	m.Write([]byte{0})
	m.Write([]byte(d))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// canonicalDir makes the same folder always spell the same: absolute, symlinks followed, cleaned, and lower-case on
// systems whose file names ignore case (macOS and Windows), so "/Users/Me/Repo" and "/users/me/repo" agree.
func canonicalDir(goos, dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	abs = filepath.Clean(abs)
	if goos == "darwin" || goos == "windows" {
		abs = strings.ToLower(abs)
	}
	return abs
}
