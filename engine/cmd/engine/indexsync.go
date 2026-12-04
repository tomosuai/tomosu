// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/indexpack"
	"github.com/tomosuai/tomosu/engine/indexsync"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/objstore"
)

// indexStoreEnv names the variable that can hold the storage location, so CI
// can keep it with the other secrets.
func indexStoreEnv() string { return brand.Env("INDEX_STORE") }

// runIndexPush uploads packaged indexes to the customer's storage.
//
// Exit codes: 0 every package uploaded or already stored; 1 any failed.
func runIndexPush(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("index push", flag.ContinueOnError)
	to := fs.String("to", "", "storage location: a folder, s3://bucket/prefix, gs://bucket/prefix or azblob://account/container/prefix (default $"+indexStoreEnv()+")")
	conc := fs.Int("concurrency", 4, "parallel uploads")
	attempts := fs.Int("attempts", 5, "tries per object before giving up")
	force := fs.Bool("force", false, "upload even when the same package is already stored")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	loc := firstNonEmpty(*to, os.Getenv(indexStoreEnv()))
	if loc == "" || len(pos) == 0 {
		return usageError{"usage: index push --to <location> <package folder | manifest | index.json>..."}
	}
	st, err := objstore.Open(loc, os.Getenv)
	if err != nil {
		return err
	}
	pkgs, err := indexsync.Collect(pos, brand.BinaryName+" "+brand.Version)
	if err != nil {
		return err
	}
	if len(pkgs) == 0 {
		return fmt.Errorf("no index packages under %s; build one with `%s index --pack`", strings.Join(pos, ", "), brand.BinaryName)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	r := indexsync.Push(ctx, st, pkgs, indexsync.PushOptions{Concurrency: *conc, Attempts: *attempts, Force: *force})
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.Encode(r)
	} else {
		for _, p := range r.Packages {
			line := fmt.Sprintf("%-10s %s", p.Status, p.Stem)
			if p.Error != "" {
				line += " — " + p.Error
			}
			fmt.Fprintln(out, line)
		}
		fmt.Fprintf(out, "%d uploaded (%d bytes), %d already stored, %d failed → %s\n", r.Uploaded, r.Bytes, r.Unchanged, r.Failed, r.Store)
	}
	if r.Failed > 0 {
		return codeError{1, fmt.Sprintf("%d of %d index packages failed to upload", r.Failed, len(pkgs))}
	}
	return nil
}

// runIndexPull copies new packages from storage into an index folder, once.
//
// Exit codes: 0 success (with or without new packages); 1 storage error;
// 3 one or more packages were rejected (digest or signature).
func runIndexPull(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("index pull", flag.ContinueOnError)
	from := fs.String("from", "", "storage location (default $"+indexStoreEnv()+")")
	to := fs.String("to", "", "index folder to fill (the engine's --index-dir)")
	keep := fs.Int("keep", 0, "keep this many packages per repository (0 = all)")
	maxAge := fs.Duration("max-age", 0, "drop packages older than this, keeping each repository's newest (0 = never)")
	var keys listFlag
	fs.Var(&keys, "index-key", "public key file that signs index packages (repeatable)")
	signed := fs.Bool("require-signed", false, "accept only packages signed by an --index-key")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	loc := firstNonEmpty(*from, os.Getenv(indexStoreEnv()))
	if loc == "" || *to == "" || len(pos) != 0 {
		return usageError{"usage: index pull --from <location> --to <index folder>"}
	}
	verify, err := indexVerify(keys, *signed)
	if err != nil {
		return err
	}
	st, err := objstore.Open(loc, os.Getenv)
	if err != nil {
		return err
	}
	p := indexsync.NewPuller(st, indexsync.PullOptions{Dir: *to, Verify: verify, Keep: *keep, MaxAge: *maxAge})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	r := p.Pull(ctx)
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.Encode(r)
	} else {
		for _, s := range r.Downloaded {
			fmt.Fprintf(out, "downloaded %s\n", s)
		}
		for k, why := range r.Rejected {
			fmt.Fprintf(out, "rejected   %s — %s\n", k, why)
		}
		for _, s := range r.Removed {
			fmt.Fprintf(out, "removed    %s (retention)\n", s)
		}
		fmt.Fprintf(out, "%d new, %d unchanged, %d rejected from %s\n", len(r.Downloaded), r.Unchanged, len(r.Rejected), r.Store)
	}
	switch {
	case r.Error != "":
		return codeError{1, r.Error}
	case len(r.Rejected) > 0:
		return codeError{3, fmt.Sprintf("%d index packages rejected", len(r.Rejected))}
	}
	return nil
}

func indexVerify(keys []string, required bool) (indexpack.Options, error) {
	if len(keys) == 0 && !required {
		return indexpack.Options{}, nil
	}
	kr, err := bundle.LoadKeyring(keys...)
	if err != nil {
		return indexpack.Options{}, fmt.Errorf("--index-key: %w", err)
	}
	return indexpack.Options{Keyring: kr, RequireSigned: required}, nil
}

// redactLocation is a storage location for messages: no query (endpoints and
// options only, but a hand-written one could carry more).
func redactLocation(loc string) string {
	if i := strings.IndexByte(loc, '?'); i >= 0 {
		return loc[:i]
	}
	return loc
}
