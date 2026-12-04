// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/transfer"
)

// Inbox is a directory that an air-gap transfer drops bundle sets into.
// Each set is a bundle, its signature and its transfer manifest. A set is
// picked up once its manifest is present; files the manifest lists that are
// still missing or short are treated as "still arriving" for Grace, then
// rejected. Processed sets move to processed/, rejected ones to rejected/
// with a <name>.reason.txt explaining why.
type Inbox struct {
	Dir   string
	Grace time.Duration
	Now   func() time.Time
}

// DefaultGrace is how long an incomplete transfer may take to finish arriving.
const DefaultGrace = 10 * time.Minute

// Process imports every complete set in the inbox, oldest bundle first, so a
// backlog of daily bundles ends with the newest one active.
func (i *Installer) Process(ib Inbox) ([]Result, error) {
	if ib.Grace == 0 {
		ib.Grace = DefaultGrace
	}
	if ib.Now == nil {
		// File modification times are wall-clock times, so the grace period
		// is measured on the wall clock too.
		ib.Now = time.Now
	}
	for _, d := range []string{"processed", "rejected"} {
		if err := os.MkdirAll(filepath.Join(ib.Dir, d), 0o755); err != nil {
			return nil, err
		}
	}
	ents, err := os.ReadDir(ib.Dir)
	if err != nil {
		return nil, err
	}
	type set struct {
		path string
		m    *transfer.Manifest
		mod  time.Time
	}
	var sets []set
	var out []Result
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, transfer.ManifestSuffix) {
			continue
		}
		p := filepath.Join(ib.Dir, name)
		fi, err := e.Info()
		if err != nil {
			continue
		}
		m, err := transfer.Read(p)
		if err != nil {
			if ib.Now().Sub(fi.ModTime()) < ib.Grace {
				out = append(out, Result{Outcome: Pending, Source: "inbox", Name: name, Reason: err.Error(), At: ib.Now().UTC()})
				continue
			}
			res := Result{Outcome: Rejected, Source: "inbox", Name: name, Reason: err.Error(), At: ib.Now().UTC()}
			if rerr := i.record(res); rerr != nil {
				return out, rerr
			}
			moveSet(ib.Dir, "rejected", []string{name}, res.Reason)
			out = append(out, res)
			continue
		}
		sets = append(sets, set{p, m, fi.ModTime()})
	}
	sort.SliceStable(sets, func(a, b int) bool { return sets[a].m.Bundle.CreatedAt.Before(sets[b].m.Bundle.CreatedAt) })

	for _, s := range sets {
		names := []string{filepath.Base(s.path)}
		for _, f := range s.m.Files {
			names = append(names, f.Name)
		}
		if why := arriving(ib.Dir, s.m); why != "" {
			if ib.Now().Sub(s.mod) < ib.Grace {
				out = append(out, Result{Outcome: Pending, Source: "inbox", Name: names[0], Reason: why, At: ib.Now().UTC()})
				continue
			}
			res := Result{Outcome: Rejected, Source: "inbox", Name: names[0], Reason: "transfer never completed: " + why, At: ib.Now().UTC()}
			if err := i.record(res); err != nil {
				return out, err
			}
			moveSet(ib.Dir, "rejected", names, res.Reason)
			out = append(out, res)
			continue
		}
		res, err := i.ImportFiles(s.path, "inbox")
		if err != nil {
			return out, err
		}
		dest := "processed"
		if res.Outcome == Rejected {
			dest = "rejected"
		}
		moveSet(ib.Dir, dest, names, res.Reason)
		out = append(out, res)
	}
	return out, nil
}

// arriving reports why a set is not fully present yet ("" when it is).
func arriving(dir string, m *transfer.Manifest) string {
	for _, f := range m.Files {
		fi, err := os.Stat(filepath.Join(dir, f.Name))
		if err != nil {
			return f.Name + " has not arrived"
		}
		if fi.Size() != f.Size {
			return fmt.Sprintf("%s is %d of %d bytes", f.Name, fi.Size(), f.Size)
		}
	}
	return ""
}

// moveSet moves files into dir/sub with a timestamp prefix, so repeated
// deliveries of the same name never collide, and writes a reason file for
// rejects.
func moveSet(dir, sub string, names []string, reason string) {
	stamp := time.Now().UTC().Format("20060102T150405.000Z") + "-"
	for _, n := range names {
		src := filepath.Join(dir, n)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		_ = os.Rename(src, filepath.Join(dir, sub, stamp+n))
	}
	if sub == "rejected" && len(names) > 0 {
		_ = os.WriteFile(filepath.Join(dir, sub, stamp+names[0]+".reason.txt"), []byte(reason+"\n"), 0o644)
	}
}

// Watch processes the inbox every interval until ctx ends. Each pass's
// results go to report (which may be nil).
func (i *Installer) Watch(ctx context.Context, ib Inbox, interval time.Duration, report func([]Result, error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		res, err := i.Process(ib)
		if report != nil && (len(res) > 0 || err != nil) {
			report(res, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
