// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package config

import (
	"strings"
	"testing"
	"time"
)

func TestIndexLocation(t *testing.T) {
	cases := []struct {
		r    Run
		want string
	}{
		{Run{}, ""},
		{Run{IndexStore: "local", IndexBucket: "b"}, ""},
		{Run{IndexStore: "s3", IndexBucket: "acme-idx"}, "s3://acme-idx"},
		{Run{IndexStore: "s3", IndexBucket: "acme-idx", IndexPrefix: "/ci/indexes/", IndexRegion: "eu-west-1"}, "s3://acme-idx/ci/indexes?region=eu-west-1"},
		{Run{IndexStore: "s3", IndexBucket: "b", IndexEndpoint: "http://minio:9000/"}, "s3://b?endpoint=http%3A%2F%2Fminio%3A9000"},
		{Run{IndexStore: "gcs", IndexBucket: "g", IndexPrefix: "p"}, "gs://g/p"},
		{Run{IndexStore: "azure", IndexAzureAccount: "acct", IndexBucket: "cont", IndexPrefix: "x"}, "azblob://acct/cont/x"},
		{Run{IndexStore: "azure", IndexBucket: "cont"}, ""},
	}
	for _, c := range cases {
		if got := c.r.IndexLocation(); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.r, got, c.want)
		}
	}
}

func TestIndexEnvSavedKeysFirst(t *testing.T) {
	proc := map[string]string{"AWS_ACCESS_KEY_ID": "proc", "AWS_SECRET_ACCESS_KEY": "procsecret", "AWS_SESSION_TOKEN": "tok", "AWS_REGION": "us-west-2"}
	get := func(k string) string { return proc[k] }
	// Nothing saved: the process environment is used as is.
	env := Run{IndexStore: "s3"}.IndexEnv(get)
	if env("AWS_ACCESS_KEY_ID") != "proc" || env("AWS_SESSION_TOKEN") != "tok" {
		t.Fatal("without saved keys the environment must be used")
	}
	env = Run{IndexStore: "s3", IndexAccessKeyID: "saved", IndexSecretKey: "s"}.IndexEnv(get)
	if env("AWS_ACCESS_KEY_ID") != "saved" || env("AWS_SECRET_ACCESS_KEY") != "s" || env("AWS_SESSION_TOKEN") != "" || env("AWS_REGION") != "us-west-2" {
		t.Fatal("saved S3 keys must win, drop the other keys' session token, and keep the rest")
	}
	env = Run{IndexStore: "gcs", IndexAccessKeyID: "id", IndexSecretKey: "sec"}.IndexEnv(get)
	if env("GCS_HMAC_ACCESS_ID") != "id" || env("GCS_HMAC_SECRET") != "sec" {
		t.Fatal("saved keys are the GCS HMAC key")
	}
	env = Run{IndexStore: "azure", IndexAzureKey: "k"}.IndexEnv(func(k string) string { return map[string]string{"AZURE_STORAGE_SAS_TOKEN": "old"}[k] })
	if env("AZURE_STORAGE_KEY") != "k" || env("AZURE_STORAGE_SAS_TOKEN") != "" {
		t.Fatal("a saved account key must not be shadowed by a SAS token from the environment")
	}
	env = Run{IndexStore: "azure", IndexAzureSAS: "sas"}.IndexEnv(nil)
	if env("AZURE_STORAGE_SAS_TOKEN") != "sas" {
		t.Fatal("saved SAS")
	}
}

func TestIndexStoreValidation(t *testing.T) {
	bad := map[string]Run{
		"index_store":         {IndexStore: "ftp"},
		"index_bucket":        {IndexStore: "s3"},
		"slashes":             {IndexStore: "gcs", IndexBucket: "a/b"},
		"index_azure_account": {IndexStore: "azure", IndexBucket: "c"},
		"index_endpoint":      {IndexStore: "s3", IndexBucket: "b", IndexEndpoint: "minio:9000"},
		"too short":           {IndexPullInterval: time.Second},
		"..":                  {IndexStore: "s3", IndexBucket: "b", IndexPrefix: "../x"},
	}
	for want, r := range bad {
		err := r.validateIndexStore()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: got %v, want an error about %q", r, err, want)
		}
	}
	for _, r := range []Run{{}, {IndexStore: "local"}, {IndexStore: "s3", IndexBucket: "b", IndexEndpoint: "https://r2.example.com"},
		{IndexStore: "azure", IndexAzureAccount: "acct", IndexBucket: "c"}, {IndexPullInterval: time.Minute}} {
		if err := r.validateIndexStore(); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

func TestIndexStoreSettingsRoundTrip(t *testing.T) {
	c := Default(t.TempDir())
	for k, v := range map[string]string{"run.index_store": "S3", "run.index_bucket": "b", "run.index_pull_interval": "5m", "run.index_secret_key": "topsecret"} {
		if err := c.Set(k, v); err != nil {
			t.Fatal(k, err)
		}
	}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range c.Settings() {
		got[e.Key] = e.Value
	}
	if got["run.index_store"] != "s3" || got["run.index_pull_interval"] != "5m0s" || got["run.index_secret_key"] == "topsecret" {
		t.Fatalf("settings: %v", got)
	}
	if !IsSecret("run.index_secret_key") || !IsSecret("run.index_azure_sas") || IsSecret("run.index_bucket") {
		t.Fatal("secret flags")
	}
	found := false
	for _, s := range c.RunSettings() {
		found = found || (s.Flag == "index-pull-interval" && s.Value == "5m0s")
	}
	if !found {
		t.Fatal("run.index_pull_interval must reach run's --index-pull-interval")
	}
}
