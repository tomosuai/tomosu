// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package objstore

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// The GET Object example from the AWS Signature Version 4 documentation.
func TestSigV4KnownVector(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	signV4(req, nil, Credentials{AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"},
		"us-east-1", "s3", time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("Authorization =\n%s\nwant\n%s", got, want)
	}
}

func env(m map[string]string) Env { return func(k string) string { return m[k] } }

func TestOpen(t *testing.T) {
	cases := []struct {
		loc  string
		env  map[string]string
		want string
		err  string
	}{
		{"/tmp/x", nil, "/tmp/x", ""},
		{"file:///tmp/x", nil, "/tmp/x", ""},
		{"s3://b/p", map[string]string{"AWS_ACCESS_KEY_ID": "a", "AWS_SECRET_ACCESS_KEY": "s"}, "s3://b/p", ""},
		{"s3://b/p", nil, "", "needs credentials"},
		{"s3:///p", map[string]string{"AWS_ACCESS_KEY_ID": "a", "AWS_SECRET_ACCESS_KEY": "s"}, "", "no bucket"},
		{"gs://b/p", map[string]string{"GCS_HMAC_ACCESS_ID": "a", "GCS_HMAC_SECRET": "s"}, "gs://b/p", ""},
		{"gs://b/p", nil, "", "HMAC"},
		{"azblob://acct/c/p", map[string]string{"AZURE_STORAGE_SAS_TOKEN": "?sv=x"}, "azblob://acct/c/p", ""},
		{"azblob://acct", map[string]string{"AZURE_STORAGE_SAS_TOKEN": "sv=x"}, "", "container"},
		{"azblob://acct/c", map[string]string{"AZURE_STORAGE_KEY": "!!"}, "", "base64"},
		{"ftp://x/y", nil, "", "unsupported"},
	}
	for _, c := range cases {
		s, err := Open(c.loc, env(c.env))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("Open(%q) err = %v, want %q", c.loc, err, c.err)
			}
			continue
		}
		if err != nil || s.String() != c.want {
			t.Errorf("Open(%q) = %v, %v", c.loc, s, err)
		}
	}
}

func TestUnsafeKeys(t *testing.T) {
	d := NewDir(t.TempDir())
	for _, k := range []string{"", "../x", "a/../../x", "a\\b", "./a"} {
		if err := d.Put(context.Background(), k, nil, ""); err == nil {
			t.Errorf("Put(%q) accepted", k)
		}
	}
}

// exercise runs the same contract against any backend.
func exercise(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Get(ctx, "missing.json", 0); !errors.Is(err, ErrNotExist) {
		t.Fatalf("Get(missing) = %v", err)
	}
	if _, err := s.Stat(ctx, "missing.json"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("Stat(missing) = %v", err)
	}
	for i, k := range []string{"repo/a@1.json.gz", "repo/a@1.manifest.json", "repo/b@2.json.gz", "other/c.json", "repo/sp ace+plus.json"} {
		if err := s.Put(ctx, k, []byte(fmt.Sprintf("data-%d", i)), "application/json"); err != nil {
			t.Fatalf("Put(%s): %v", k, err)
		}
	}
	b, err := s.Get(ctx, "repo/b@2.json.gz", 0)
	if err != nil || string(b) != "data-2" {
		t.Fatalf("Get = %q, %v", b, err)
	}
	if _, err := s.Get(ctx, "repo/b@2.json.gz", 3); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Get(max 3) = %v", err)
	}
	o, err := s.Stat(ctx, "repo/a@1.json.gz")
	if err != nil || o.Size != 6 {
		t.Fatalf("Stat = %+v, %v", o, err)
	}
	list, err := s.List(ctx, "repo/")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range list {
		keys = append(keys, o.Key)
	}
	want := "repo/a@1.json.gz repo/a@1.manifest.json repo/b@2.json.gz repo/sp ace+plus.json"
	if strings.Join(keys, " ") != want {
		t.Fatalf("List = %v", keys)
	}
	all, _ := s.List(ctx, "")
	if len(all) != 5 {
		t.Fatalf("List(all) = %v", all)
	}
	if err := s.Delete(ctx, "repo/a@1.json.gz"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "repo/a@1.json.gz"); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := s.Get(ctx, "repo/a@1.json.gz", 0); !errors.Is(err, ErrNotExist) {
		t.Fatalf("Get(deleted) = %v", err)
	}
}

func TestDir(t *testing.T) { exercise(t, NewDir(t.TempDir())) }

// fakeObjects is an in-memory bucket shared by the fake servers.
type fakeObjects struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (f *fakeObjects) keys(prefix string) []string {
	var ks []string
	for k := range f.objs {
		if strings.HasPrefix(k, prefix) {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	return ks
}

func TestS3AgainstFakeServer(t *testing.T) {
	fo := &fakeObjects{objs: map[string][]byte{}}
	var sawToken bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AK/") || r.Header.Get("X-Amz-Date") == "" {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
			return
		}
		// Re-sign what the server received; it must match.
		check := r.Clone(context.Background())
		check.URL.Scheme, check.URL.Host = "http", r.Host
		check.Header.Del("Authorization")
		check.Header.Del("Accept-Encoding")
		body, _ := io.ReadAll(r.Body)
		sig := check.Header.Get("X-Amz-Date")
		ts, _ := time.Parse("20060102T150405Z", sig)
		check.Header.Del("X-Amz-Date")
		check.Header.Del("X-Amz-Content-Sha256")
		check.Header.Del("X-Amz-Security-Token")
		signV4(check, body, Credentials{AccessKey: "AK", SecretKey: "SK", SessionToken: r.Header.Get("X-Amz-Security-Token")}, "eu-west-1", "s3", ts)
		if check.Header.Get("Authorization") != auth {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "<Error><Code>SignatureDoesNotMatch</Code></Error>")
			return
		}
		sawToken = sawToken || r.Header.Get("X-Amz-Security-Token") == "TOK"
		fo.mu.Lock()
		defer fo.mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/bkt")
		key := strings.TrimPrefix(path, "/")
		switch {
		case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
			ks := fo.keys(r.URL.Query().Get("prefix"))
			start := 0
			if tok := r.URL.Query().Get("continuation-token"); tok != "" {
				fmt.Sscanf(tok, "%d", &start)
			}
			end := start + 2
			type c struct {
				Key          string
				Size         int64
				ETag         string
				LastModified string
			}
			type res struct {
				XMLName               xml.Name `xml:"ListBucketResult"`
				Contents              []c
				IsTruncated           bool
				NextContinuationToken string `xml:",omitempty"`
			}
			out := res{}
			for i := start; i < end && i < len(ks); i++ {
				out.Contents = append(out.Contents, c{Key: ks[i], Size: int64(len(fo.objs[ks[i]])), ETag: `"e"`, LastModified: "2026-11-13T00:00:00.000Z"})
			}
			if end < len(ks) {
				out.IsTruncated, out.NextContinuationToken = true, fmt.Sprint(end)
			}
			xml.NewEncoder(w).Encode(out)
		case r.Method == http.MethodPut:
			fo.objs[key] = body
		case r.Method == http.MethodGet || r.Method == http.MethodHead:
			b, ok := fo.objs[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				if r.Method == http.MethodGet {
					io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
				}
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(b)))
			w.Header().Set("ETag", `"e"`)
			if r.Method == http.MethodGet {
				w.Write(b)
			}
		case r.Method == http.MethodDelete:
			delete(fo.objs, key)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	s, err := Open("s3://bkt/team?endpoint="+srv.URL+"&region=eu-west-1", env(map[string]string{"AWS_ACCESS_KEY_ID": "AK", "AWS_SECRET_ACCESS_KEY": "SK", "AWS_SESSION_TOKEN": "TOK"}))
	if err != nil {
		t.Fatal(err)
	}
	exercise(t, s)
	if !sawToken {
		t.Error("session token not sent")
	}
	for k := range fo.objs {
		if !strings.HasPrefix(k, "team/") {
			t.Errorf("object %q outside the prefix", k)
		}
	}
	bad, _ := Open("s3://bkt/team?endpoint="+srv.URL+"&region=eu-west-1", env(map[string]string{"AWS_ACCESS_KEY_ID": "AK", "AWS_SECRET_ACCESS_KEY": "wrong"}))
	if err := bad.Put(context.Background(), "x", []byte("1"), ""); !errors.Is(err, ErrAuth) {
		t.Errorf("wrong secret: %v", err)
	}
}

func TestWebIdentityCredentials(t *testing.T) {
	sts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("Action") != "AssumeRoleWithWebIdentity" || r.Form.Get("WebIdentityToken") != "jwt" || r.Form.Get("RoleArn") != "arn:role" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprintf(w, `<AssumeRoleWithWebIdentityResponse><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>TMP</AccessKeyId><SecretAccessKey>S</SecretAccessKey><SessionToken>T</SessionToken><Expiration>%s</Expiration></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	}))
	defer sts.Close()
	tf := t.TempDir() + "/token"
	writeFile(t, tf, "jwt\n")
	src, err := awsCreds(env(map[string]string{"AWS_WEB_IDENTITY_TOKEN_FILE": tf, "AWS_ROLE_ARN": "arn:role", "AWS_ENDPOINT_URL_STS": sts.URL}), "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	c, err := src.Get(context.Background())
	if err != nil || c.AccessKey != "TMP" || c.SessionToken != "T" {
		t.Fatalf("creds = %+v, %v", c, err)
	}
}

func TestAzureAgainstFakeServer(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte("secret-key-bytes"))
	for _, mode := range []string{"sharedkey", "sas"} {
		t.Run(mode, func(t *testing.T) {
			fo := &fakeObjects{objs: map[string][]byte{}}
			var verifier *Azure
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if mode == "sas" {
					if r.URL.Query().Get("sig") != "abc" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
				} else {
					check := r.Clone(context.Background())
					check.ContentLength = int64(len(body))
					got := r.Header.Get("Authorization")
					check.Header.Del("Authorization")
					q := r.URL.Query()
					verifier.signSharedKey(check, q)
					if got == "" || check.Header.Get("Authorization") != got {
						w.WriteHeader(http.StatusForbidden)
						return
					}
				}
				if r.Header.Get("x-ms-version") == "" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				fo.mu.Lock()
				defer fo.mu.Unlock()
				p := strings.TrimPrefix(r.URL.Path, "/devstoreaccount1/idx")
				key := strings.TrimPrefix(p, "/")
				q := r.URL.Query()
				switch {
				case r.Method == http.MethodGet && q.Get("comp") == "list":
					ks := fo.keys(q.Get("prefix"))
					start := 0
					fmt.Sscanf(q.Get("marker"), "%d", &start)
					var sb strings.Builder
					sb.WriteString("<EnumerationResults><Blobs>")
					for i := start; i < start+2 && i < len(ks); i++ {
						fmt.Fprintf(&sb, "<Blob><Name>%s</Name><Properties><Content-Length>%d</Content-Length><Etag>0x1</Etag><Last-Modified>Fri, 13 Nov 2026 00:00:00 GMT</Last-Modified></Properties></Blob>", ks[i], len(fo.objs[ks[i]]))
					}
					sb.WriteString("</Blobs><NextMarker>")
					if start+2 < len(ks) {
						fmt.Fprint(&sb, start+2)
					}
					sb.WriteString("</NextMarker></EnumerationResults>")
					io.WriteString(w, sb.String())
				case r.Method == http.MethodPut:
					if r.Header.Get("x-ms-blob-type") != "BlockBlob" {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					fo.objs[key] = body
					w.WriteHeader(http.StatusCreated)
				case r.Method == http.MethodGet || r.Method == http.MethodHead:
					b, ok := fo.objs[key]
					if !ok {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					w.Header().Set("Content-Length", fmt.Sprint(len(b)))
					if r.Method == http.MethodGet {
						w.Write(b)
					}
				case r.Method == http.MethodDelete:
					if _, ok := fo.objs[key]; !ok {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					delete(fo.objs, key)
					w.WriteHeader(http.StatusAccepted)
				}
			}))
			defer srv.Close()
			e := map[string]string{"AZURE_STORAGE_KEY": key}
			if mode == "sas" {
				e = map[string]string{"AZURE_STORAGE_SAS_TOKEN": "?sv=2021&sig=abc"}
			}
			s, err := Open("azblob://devstoreaccount1/idx?endpoint="+srv.URL+"/devstoreaccount1", env(e))
			if err != nil {
				t.Fatal(err)
			}
			verifier = s.(*Azure)
			exercise(t, s)
		})
	}
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}
