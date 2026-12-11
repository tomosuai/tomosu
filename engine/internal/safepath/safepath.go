// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package safepath joins a repository-relative path that came from an
// index, a finding or a model to a folder, refusing any path that would
// leave the folder, directly or through a symbolic link (review C3).
package safepath

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnsafe is a path that is not relative, or that leaves its folder.
var ErrUnsafe = errors.New("unsafe path")

// Valid says whether p is a relative, slash-separated path that stays
// inside the folder it is joined to: no leading slash or drive letter, no
// backslashes, no "." or ".." segments, no NUL.
func Valid(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
		return false
	}
	if len(p) >= 2 && p[1] == ':' {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// Join returns root joined with the slash-separated rel, or ErrUnsafe when
// rel is not Valid or the result, once symbolic links are followed, is
// outside root. A path that does not exist yet (a file about to be
// written) is checked through its nearest existing parent.
func Join(root, rel string) (string, error) {
	if !Valid(rel) {
		return "", fmt.Errorf("%w: %q", ErrUnsafe, rel)
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	realRoot, _ = filepath.Abs(realRoot)
	probe := full
	for {
		real, err := filepath.EvalSymlinks(probe)
		if err == nil {
			real, _ = filepath.Abs(real)
			if !inside(realRoot, real) {
				return "", fmt.Errorf("%w: %q leaves its folder", ErrUnsafe, rel)
			}
			return full, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(probe)
		if parent == probe || !inside(filepath.Clean(root), parent) && filepath.Clean(parent) != filepath.Clean(root) {
			return full, nil
		}
		probe = parent
	}
}

// ReadFile reads root/rel, refusing unsafe paths.
func ReadFile(root, rel string) ([]byte, error) {
	p, err := Join(root, rel)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

func inside(root, p string) bool {
	r, err := filepath.Rel(root, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r)
}
