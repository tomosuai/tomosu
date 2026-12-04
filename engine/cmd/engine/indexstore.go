// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/indexpack"
	"github.com/tomosuai/tomosu/engine/objstore"
	"github.com/tomosuai/tomosu/engine/ui"
)

// TestIndexStore checks the code index storage as the Settings form has it,
// before anything is saved: the saved values with the form's changes on top
// (an empty secret keeps the saved one). It only lists; nothing is written.
func (c *console) TestIndexStore(changes map[string]string) ui.IndexStoreTest {
	next := *c.current()
	for k, v := range changes {
		if !strings.HasPrefix(k, "run.index_") {
			continue
		}
		v = strings.TrimSpace(v)
		if v == "" && config.IsSecret(k) {
			continue
		}
		if err := next.Set(k, v); err != nil {
			return ui.IndexStoreTest{Problem: err.Error()}
		}
	}
	if err := next.Check(); err != nil {
		return ui.IndexStoreTest{Problem: err.Error()}
	}
	loc := next.Run.IndexLocation()
	if loc == "" {
		dir := firstNonEmpty(next.Run.IndexDir, c.indexDir, filepath.Join(c.dataDir, "indexes"))
		n, err := countLocalIndexes(dir)
		if err != nil {
			return ui.IndexStoreTest{Location: dir, Problem: "The index folder " + dir + " cannot be read: " + err.Error()}
		}
		return ui.IndexStoreTest{OK: true, Location: dir, Packages: n,
			Message: fmt.Sprintf("Local folder %s: %d code index%s found.", dir, n, pluralES(n))}
	}
	label := redactLocation(loc)
	st, err := objstore.Open(loc, next.Run.IndexEnv(os.Getenv))
	if err != nil {
		return ui.IndexStoreTest{Location: label, Problem: "Cannot use " + label + ": " + err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	objs, err := st.List(ctx, "")
	if err != nil {
		return ui.IndexStoreTest{Location: label, Problem: "Could not list " + label + ": " + err.Error()}
	}
	var newest time.Time
	n := 0
	for _, o := range objs {
		if strings.HasSuffix(o.Key, indexpack.ManifestExt) {
			n++
			if o.Modified.After(newest) {
				newest = o.Modified
			}
		}
	}
	msg := fmt.Sprintf("Connected to %s: %d code index package%s", label, n, pluralS(n))
	if n > 0 && !newest.IsZero() {
		msg += ", newest uploaded " + newest.Local().Format("2006-01-02 15:04")
	}
	msg += "."
	if n == 0 {
		msg += " Nothing to pull yet: have CI run `index push --to " + label + " <index folder>`."
	}
	return ui.IndexStoreTest{OK: true, Location: label, Packages: n, Newest: newest, Message: msg}
}

func countLocalIndexes(dir string) (int, error) {
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range ents {
		// A package is a manifest and its data file: count it once.
		if !e.IsDir() && indexpack.IsIndexFile(filepath.Join(dir, e.Name())) && !strings.HasSuffix(e.Name(), indexpack.DataExt) {
			n++
		}
	}
	return n, nil
}

func pluralES(n int) string {
	if n == 1 {
		return ""
	}
	return "es"
}
