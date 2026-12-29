// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package safepath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestValid(t *testing.T) {
	for p, want := range map[string]bool{
		"app.py": true, "src/a/b.go": true, ".github/x.yml": true, "a..b/c": true,
		"": false, "/etc/passwd": false, "../x": false, "a/../../x": false, "a/./b": false,
		"a//b": false, `a\b`: false, "C:/x": false, "c:x": false, "a\x00b": false, "a/": false,
	} {
		if got := Valid(p); got != want {
			t.Errorf("Valid(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestJoinStaysInside(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600)
	os.MkdirAll(filepath.Join(root, "src"), 0o700)
	os.WriteFile(filepath.Join(root, "src", "app.py"), []byte("x"), 0o600)
	// Links that point out of the folder.
	os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "src", "link.py"))
	os.Symlink(outside, filepath.Join(root, "out"))
	// A link that stays inside is fine.
	os.Symlink(filepath.Join(root, "src", "app.py"), filepath.Join(root, "alias.py"))

	if b, err := ReadFile(root, "src/app.py"); err != nil || string(b) != "x" {
		t.Fatalf("plain file: %q %v", b, err)
	}
	if _, err := ReadFile(root, "alias.py"); err != nil {
		t.Fatalf("link inside: %v", err)
	}
	for _, rel := range []string{"src/link.py", "out/secret", "out/new.py", "../x", "/etc/passwd"} {
		if _, err := Join(root, rel); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%q: want ErrUnsafe, got %v", rel, err)
		}
	}
	// A file about to be written in a new folder.
	if p, err := Join(root, "new/dir/file.go"); err != nil || p != filepath.Join(root, "new", "dir", "file.go") {
		t.Errorf("new file: %q %v", p, err)
	}
}
