// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package objstore is the storage the code indexes travel through: CI
// writes packaged indexes to the customer's own bucket and the engine reads
// them from there. Backends:
//
//	/path or file:///path                 a local or mounted folder
//	s3://bucket/prefix                    Amazon S3 and S3-compatible stores
//	                                      (MinIO, Ceph, R2, Wasabi; ?endpoint=)
//	gs://bucket/prefix                    Google Cloud Storage (S3-compatible
//	                                      XML API with HMAC keys)
//	azblob://account/container/prefix     Azure Blob Storage (Azurite: ?endpoint=)
//
// The backends speak each service's REST API with the standard library, so
// the engine carries no cloud SDK. Credentials come from the environment
// (and, on Kubernetes, workload identity for S3), never from a URL.
package objstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
)

// Object is one stored object.
type Object struct {
	Key      string // relative to the store's prefix, slash-separated
	Size     int64
	ETag     string
	Modified time.Time
}

// Store is an object store rooted at a prefix.
type Store interface {
	// Put writes an object, replacing any object with that key.
	Put(ctx context.Context, key string, data []byte, contentType string) error
	// Get reads an object. It fails with ErrNotExist when there is none and
	// with ErrTooLarge past max bytes (0 = DefaultMaxObject).
	Get(ctx context.Context, key string, max int64) ([]byte, error)
	// Stat describes an object, or fails with ErrNotExist.
	Stat(ctx context.Context, key string) (Object, error)
	// List returns the objects whose key starts with prefix, in key order.
	List(ctx context.Context, prefix string) ([]Object, error)
	// Delete removes an object; deleting a missing object is not an error.
	Delete(ctx context.Context, key string) error
	// String names the store for messages, without credentials.
	String() string
}

// DefaultMaxObject bounds a Get: 2 GiB, the decompressed index limit.
const DefaultMaxObject = 2 << 30

// Errors every backend maps its own failures to, so callers handle one set: a
// missing object, one over the size limit, and refused credentials.
var (
	ErrNotExist = errors.New("object does not exist")
	ErrTooLarge = errors.New("object is larger than allowed")
	ErrAuth     = errors.New("storage credentials were refused")
)

// Env reads configuration from the environment; tests replace it.
type Env func(string) string

// Open returns the store a location names. env supplies credentials.
func Open(location string, env Env) (Store, error) {
	if env == nil {
		env = func(string) string { return "" }
	}
	if !strings.Contains(location, "://") {
		return NewDir(location), nil
	}
	u, err := url.Parse(location)
	if err != nil {
		return nil, fmt.Errorf("storage location %q: %w", location, err)
	}
	switch u.Scheme {
	case "file":
		return NewDir(u.Path), nil
	case "s3":
		return newS3FromURL(u, env)
	case "gs":
		return newGCSFromURL(u, env)
	case "azblob", "az":
		return newAzureFromURL(u, env)
	}
	return nil, fmt.Errorf("storage location %q: unsupported scheme %q (use a folder, s3://, gs:// or azblob://)", location, u.Scheme)
}

// cleanKey rejects keys that could escape the prefix.
func cleanKey(key string) (string, error) {
	key = strings.TrimLeft(key, "/")
	if key == "" {
		return "", errors.New("empty object key")
	}
	for _, part := range strings.Split(key, "/") {
		if part == ".." || part == "." {
			return "", fmt.Errorf("unsafe object key %q", key)
		}
	}
	if strings.ContainsAny(key, "\\\x00") {
		return "", fmt.Errorf("unsafe object key %q", key)
	}
	return key, nil
}

func joinPrefix(prefix, key string) string {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return key
	}
	return prefix + "/" + key
}

func readLimited(r io.Reader, max int64) ([]byte, error) {
	if max <= 0 {
		max = DefaultMaxObject
	}
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, ErrTooLarge
	}
	return b, nil
}
