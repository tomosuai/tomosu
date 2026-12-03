// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/indexpack"
	"github.com/tomosuai/tomosu/engine/indexsync"
)

func TestConsoleTestIndexStoreS3(t *testing.T) {
	var gotAuth, gotPath, gotPrefix string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath, gotPrefix = r.Header.Get("Authorization"), r.URL.Path, r.URL.Query().Get("prefix")
		if !strings.Contains(gotAuth, "Credential=AKSAVED/") {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `<Error><Code>InvalidAccessKeyId</Code></Error>`)
			return
		}
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated>
<Contents><Key>ci/a.manifest.json</Key><Size>10</Size><LastModified>2026-11-18T10:00:00Z</LastModified></Contents>
<Contents><Key>ci/a.json.gz</Key><Size>99</Size><LastModified>2026-11-18T10:00:00Z</LastModified></Contents>
<Contents><Key>ci/b.manifest.json</Key><Size>10</Size><LastModified>2026-11-19T09:30:00Z</LastModified></Contents>
</ListBucketResult>`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgFile, []byte("version: 1\nrun:\n  index_store: s3\n  index_bucket: idx\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "AKPROCESS")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "x")
	c := &console{cfgFile: cfgFile, dataDir: dir}
	// The form's values on top of the saved ones; keys typed in the form win over the environment.
	res := c.TestIndexStore(map[string]string{"run.index_prefix": "ci", "run.index_endpoint": srv.URL,
		"run.index_access_key_id": "AKSAVED", "run.index_secret_key": "s3cret"})
	if !res.OK || res.Packages != 2 || !strings.Contains(res.Message, "2 code index packages") {
		t.Fatalf("result: %+v (auth %q)", res, gotAuth)
	}
	if strings.Trim(gotPath, "/") != "idx" || gotPrefix != "ci/" || strings.Contains(res.Location, "?") {
		t.Fatalf("request path %q prefix %q location %q", gotPath, gotPrefix, res.Location)
	}
	// Without the typed keys the environment's are used, and refused: the test says so.
	res = c.TestIndexStore(map[string]string{"run.index_endpoint": srv.URL, "run.index_access_key_id": "", "run.index_secret_key": ""})
	if res.OK || !strings.Contains(res.Problem, "Could not list") {
		t.Fatalf("refused keys must fail the test: %+v", res)
	}
	// An invalid form is refused before anything is contacted.
	if res := c.TestIndexStore(map[string]string{"run.index_bucket": "a/b"}); res.OK || !strings.Contains(res.Problem, "run.index_bucket") {
		t.Fatalf("invalid bucket: %+v", res)
	}
}

func TestConsoleTestIndexStoreLocal(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "indexes")
	_ = os.MkdirAll(idx, 0o755)
	for _, f := range []string{"shop.json", "p.manifest.json", "p.json.gz", ".hidden.json", "notes.txt"} {
		_ = os.WriteFile(filepath.Join(idx, f), []byte("{}"), 0o644)
	}
	c := &console{cfgFile: filepath.Join(dir, "none.yaml"), dataDir: dir, indexDir: idx}
	res := c.TestIndexStore(map[string]string{"run.index_store": "local"})
	if !res.OK || res.Packages != 2 || res.Location != idx {
		t.Fatalf("local: %+v", res)
	}
}

// fakeBucket is a tiny S3 that serves fixed objects (path style), enough for
// the engine to list and download index packages.
func fakeBucket(t *testing.T, bucket string, objs map[string][]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=AKIDX/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/"+bucket), "/")
		if key == "" && r.URL.Query().Get("list-type") == "2" {
			var b strings.Builder
			b.WriteString("<ListBucketResult><IsTruncated>false</IsTruncated>")
			for k, v := range objs {
				fmt.Fprintf(&b, "<Contents><Key>%s</Key><Size>%d</Size><ETag>\"%x\"</ETag><LastModified>2026-11-19T09:00:00Z</LastModified></Contents>", k, len(v), len(v))
			}
			b.WriteString("</ListBucketResult>")
			fmt.Fprint(w, b.String())
			return
		}
		v, ok := objs[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, "<Error><Code>NoSuchKey</Code></Error>")
			return
		}
		w.Header().Set("ETag", fmt.Sprintf("\"%x\"", len(v)))
		w.Write(v)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Settings → Code indexes with S3 chosen: on start the engine pulls the
// bucket's index packages into its index folder and links them, using the
// keys saved in Settings.
func TestRunPullsIndexesFromTheStorageInSettings(t *testing.T) {
	_, src := scanFixture(t)
	plain := filepath.Join(t.TempDir(), "other.json")
	if _, err := cli(t, "index", src, "--repo", "acme/other", "--commit", "c9", "--out", plain); err != nil {
		t.Fatal(err)
	}
	pkgs, err := indexsync.Collect([]string{plain}, "test")
	if err != nil || len(pkgs) != 1 {
		t.Fatalf("package: %v %d", err, len(pkgs))
	}
	p := pkgs[0]
	bucket := fakeBucket(t, "idx", map[string][]byte{
		"ci/" + p.Stem + indexpack.ManifestExt: p.Manifest,
		"ci/" + p.Info.Data.Name:               p.Data,
	})
	t.Setenv(envName("RUN_INDEX_ACCESS_KEY_ID"), "AKIDX")
	t.Setenv(envName("RUN_INDEX_SECRET_KEY"), "secret")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv(envName("INDEX_STORE"), "")
	e := startConsole(t, "run:\n  index_store: s3\n  index_bucket: idx\n  index_prefix: ci\n  index_endpoint: "+bucket.URL+"\n")
	if _, err := os.Stat(filepath.Join(e.data, "indexes", p.Info.Data.Name)); err != nil {
		t.Fatalf("the package was not pulled into the index folder: %v", err)
	}
	if page := e.get(t, "/indexes"); !strings.Contains(page, "acme/other") {
		t.Errorf("the pulled index is not loaded:\n%s", between(page, "<main", "</main>"))
	}
	if page := e.get(t, "/settings"); !strings.Contains(page, `id="code-indexes"`) || !strings.Contains(page, `<option value="s3" selected>`) ||
		strings.Contains(page, "secret\"") || !strings.Contains(page, `data-store="azure" hidden`) {
		t.Errorf("settings page:\n%s", between(page, `id="code-indexes"`, "</table>"))
	}
	// Test connection, from the form, without saving.
	code, out := e.post(t, "/settings/index-store/test", url.Values{"set.run.index_store": {"s3"}, "set.run.index_bucket": {"idx"},
		"set.run.index_prefix": {"ci"}, "set.run.index_endpoint": {bucket.URL}, "set.run.index_secret_key": {""}, "secret.run.index_secret_key": {"1"}})
	if code != 200 || out["packages"] != float64(1) {
		t.Fatalf("test connection: %d %v", code, out)
	}
	b, _ := os.ReadFile(e.cfg)
	if strings.Contains(string(b), "index_secret_key") {
		t.Error("a test must not save anything, and secrets never go to the config file")
	}
}
