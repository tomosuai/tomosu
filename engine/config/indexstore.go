// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Where the code indexes live (run.index_store). Local is the index folder
// alone; the others are the customer's own bucket, which CI pushes index
// packages to (`index push`) and the engine pulls from into the folder.
const (
	IndexStoreLocal = "local"
	IndexStoreS3    = "s3"
	IndexStoreGCS   = "gcs"
	IndexStoreAzure = "azure"
)

// IndexStores are the choices, in the order the console offers them.
var IndexStores = []string{IndexStoreLocal, IndexStoreS3, IndexStoreGCS, IndexStoreAzure}

// MinIndexPullInterval keeps the engine from asking the bucket too often.
const MinIndexPullInterval = 10 * time.Second

func (r Run) indexStoreKind() string {
	if r.IndexStore == "" {
		return IndexStoreLocal
	}
	return r.IndexStore
}

func (r Run) validateIndexStore() error {
	kind := r.indexStoreKind()
	known := false
	for _, k := range IndexStores {
		known = known || k == kind
	}
	if !known {
		return fmt.Errorf("run.index_store %q is not valid; use %s", r.IndexStore, strings.Join(IndexStores, ", "))
	}
	if r.IndexPullInterval < 0 || (r.IndexPullInterval > 0 && r.IndexPullInterval < MinIndexPullInterval) {
		return fmt.Errorf("run.index_pull_interval %s is too short; use at least %s", r.IndexPullInterval, MinIndexPullInterval)
	}
	if kind == IndexStoreLocal {
		return nil
	}
	name := "run.index_bucket"
	if kind == IndexStoreAzure {
		name = "run.index_bucket (the container)"
		if !safeName(r.IndexAzureAccount) {
			return errors.New("run.index_azure_account is needed for azure: the storage account name, letters and digits only")
		}
	}
	if !safeName(r.IndexBucket) {
		return fmt.Errorf("%s is needed for %s: a name without spaces or slashes (put folders in run.index_prefix)", name, kind)
	}
	if strings.Contains(r.IndexPrefix, "..") {
		return errors.New("run.index_prefix cannot contain ..")
	}
	if r.IndexEndpoint != "" {
		u, err := url.Parse(r.IndexEndpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("run.index_endpoint %q must look like https://storage.example.com:9000", r.IndexEndpoint)
		}
	}
	return nil
}

func safeName(s string) bool {
	return s != "" && !strings.ContainsAny(s, "/\\ ?#")
}

// IndexLocation is the storage location the engine pulls code indexes from
// (s3://, gs:// or azblob://), or "" when the index folder is the only place.
func (r Run) IndexLocation() string {
	kind := r.indexStoreKind()
	if kind == IndexStoreLocal || r.IndexBucket == "" {
		return ""
	}
	prefix := strings.Trim(r.IndexPrefix, "/")
	path := func(parts ...string) string {
		var keep []string
		for _, p := range parts {
			if p != "" {
				keep = append(keep, p)
			}
		}
		return strings.Join(keep, "/")
	}
	q := url.Values{}
	if r.IndexEndpoint != "" {
		q.Set("endpoint", strings.TrimRight(r.IndexEndpoint, "/"))
	}
	var loc string
	switch kind {
	case IndexStoreS3:
		if r.IndexRegion != "" {
			q.Set("region", r.IndexRegion)
		}
		loc = "s3://" + path(r.IndexBucket, prefix)
	case IndexStoreGCS:
		loc = "gs://" + path(r.IndexBucket, prefix)
	case IndexStoreAzure:
		if r.IndexAzureAccount == "" {
			return ""
		}
		loc = "azblob://" + path(r.IndexAzureAccount, r.IndexBucket, prefix)
	default:
		return ""
	}
	if len(q) > 0 {
		loc += "?" + q.Encode()
	}
	return loc
}

// IndexEnv is the environment the storage client reads its credentials
// from: the keys saved in the settings first, then the process environment
// (AWS_*, GCS_HMAC_*, AZURE_STORAGE_*, workload identity).
func (r Run) IndexEnv(fallback func(string) string) func(string) string {
	if fallback == nil {
		fallback = func(string) string { return "" }
	}
	saved := map[string]string{}
	switch r.indexStoreKind() {
	case IndexStoreS3:
		if r.IndexAccessKeyID != "" && r.IndexSecretKey != "" {
			saved["AWS_ACCESS_KEY_ID"], saved["AWS_SECRET_ACCESS_KEY"] = r.IndexAccessKeyID, r.IndexSecretKey
			saved["AWS_SESSION_TOKEN"] = "" // a session token belongs to other keys
		}
	case IndexStoreGCS:
		if r.IndexAccessKeyID != "" && r.IndexSecretKey != "" {
			saved["GCS_HMAC_ACCESS_ID"], saved["GCS_HMAC_SECRET"] = r.IndexAccessKeyID, r.IndexSecretKey
		}
	case IndexStoreAzure:
		if r.IndexAzureSAS != "" {
			saved["AZURE_STORAGE_SAS_TOKEN"] = r.IndexAzureSAS
		} else if r.IndexAzureKey != "" {
			saved["AZURE_STORAGE_KEY"], saved["AZURE_STORAGE_SAS_TOKEN"] = r.IndexAzureKey, ""
		}
	}
	return func(k string) string {
		if v, ok := saved[k]; ok {
			return v
		}
		return fallback(k)
	}
}
