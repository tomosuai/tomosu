// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/install"
	"github.com/tomosuai/tomosu/engine/internal/testbundle"
)

const token = "0123456789abcdef0123"

var t0 = time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)

func setup(t *testing.T) (*httptest.Server, *install.Installer, *testbundle.Key) {
	t.Helper()
	k := testbundle.NewKey(t, t.TempDir())
	inst, err := install.New(install.Config{DataDir: t.TempDir(), Keyring: k.Keyring, Now: func() time.Time { return t0 }})
	if err != nil {
		t.Fatal(err)
	}
	h, err := Handler(Config{Installer: inst, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, inst, k
}

func upload(t *testing.T, url, tok string, files map[string][]byte, html bool) (*http.Response, string) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for field, data := range files {
		fw, _ := w.CreateFormFile(field, field+".json")
		fw.Write(data)
	}
	if html {
		w.WriteField("format", "html")
		w.WriteField("token", tok)
	}
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, url+"/api/rules/import", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if !html && tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestUploadNeedsTheToken(t *testing.T) {
	srv, inst, k := setup(t)
	data, sig := testbundle.Make(t, k, testbundle.Options{Version: "v1", CreatedAt: t0})
	for _, tok := range []string{"", "wrong-token-wrong-token"} {
		resp, _ := upload(t, srv.URL, tok, map[string][]byte{"bundle": data, "signature": sig}, false)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("token %q: status %d", tok, resp.StatusCode)
		}
	}
	if st, _ := inst.Status(); st.Active != nil {
		t.Fatal("unauthenticated upload installed a bundle")
	}
}

func TestUploadInstallsThroughTheSharedPath(t *testing.T) {
	srv, inst, k := setup(t)
	data, sig := testbundle.Make(t, k, testbundle.Options{Version: "v1", CreatedAt: t0})
	resp, body := upload(t, srv.URL, token, map[string][]byte{"bundle": data, "signature": sig}, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var r install.Result
	json.Unmarshal([]byte(body), &r)
	if r.Outcome != install.Installed || r.Source != "ui" {
		t.Fatalf("%+v", r)
	}
	st, _ := inst.Status()
	if st.Active == nil || st.Active.Version != "v1" {
		t.Fatalf("%+v", st.Active)
	}

	// Same bundle again through the HTML form: already current, page renders.
	resp, body = upload(t, srv.URL, token, map[string][]byte{"bundle": data, "signature": sig}, true)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "already-current") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestTamperedUploadRejectedWithReason(t *testing.T) {
	srv, inst, k := setup(t)
	data, sig := testbundle.Make(t, k, testbundle.Options{Version: "v1", CreatedAt: t0})
	bad := bytes.Replace(data, []byte("candidate"), []byte("active   "), 1)
	resp, body := upload(t, srv.URL, token, map[string][]byte{"bundle": bad, "signature": sig}, false)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "does not match") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if st, _ := inst.Status(); st.Active != nil || st.LastAttempt().Source != "ui" {
		t.Fatalf("%+v", st)
	}
	resp, _ = upload(t, srv.URL, token, map[string][]byte{"bundle": data}, false)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing signature: %d", resp.StatusCode)
	}
}

func TestStatusPageAndAPI(t *testing.T) {
	srv, _, k := setup(t)
	data, sig := testbundle.Make(t, k, testbundle.Options{Version: "v7", CreatedAt: t0})
	upload(t, srv.URL, token, map[string][]byte{"bundle": data, "signature": sig}, false)

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	page := string(b)
	if !strings.Contains(page, "v7") || !strings.Contains(page, "Upload a bundle") {
		t.Fatal("page missing status or upload form")
	}
	if strings.Contains(page, token) {
		t.Fatal("token must never be rendered into the page")
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("csp %q", csp)
	}
	resp, _ = http.Get(srv.URL + "/api/rules/status")
	var st install.Status
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st.Active == nil || st.Active.Version != "v7" {
		t.Fatalf("%+v", st)
	}
}

func TestRollbackNeedsToken(t *testing.T) {
	srv, inst, k := setup(t)
	for i, v := range []string{"v1", "v2"} {
		d, s := testbundle.Make(t, k, testbundle.Options{Version: v, CreatedAt: t0.Add(time.Duration(i) * time.Hour)})
		upload(t, srv.URL, token, map[string][]byte{"bundle": d, "signature": s}, false)
	}
	resp, _ := http.Post(srv.URL+"/api/rules/rollback", "application/x-www-form-urlencoded", strings.NewReader("token=nope"))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("%d", resp.StatusCode)
	}
	resp, _ = http.Post(srv.URL+"/api/rules/rollback", "application/x-www-form-urlencoded", strings.NewReader("token="+token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%d", resp.StatusCode)
	}
	if st, _ := inst.Status(); st.Active.Version != "v1" {
		t.Fatalf("active %s", st.Active.Version)
	}
}

func TestShortTokenRefused(t *testing.T) {
	k := testbundle.NewKey(t, t.TempDir())
	inst, _ := install.New(install.Config{DataDir: t.TempDir(), Keyring: k.Keyring})
	if _, err := Handler(Config{Installer: inst, Token: "short"}); err == nil {
		t.Fatal("short token accepted")
	}
}

// Review C5: an upload with a wrong key in the header, or with no key and
// no session, is refused without reading its body.
func TestUploadRefusedBeforeReading(t *testing.T) {
	h, err := Handler(Config{Installer: &install.Installer{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	for _, auth := range []string{"Bearer wrong-key-0000000000", ""} {
		body := &noRead{t: t}
		req := httptest.NewRequest(http.MethodPost, "/api/rules/import", body)
		req.Header.Set("Content-Type", "application/octet-stream")
		if auth != "" {
			req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || body.read {
			t.Errorf("auth %q: %d, body read: %v", auth, rec.Code, body.read)
		}
	}
}

// noRead is a request body that records being read.
type noRead struct {
	t    *testing.T
	read bool
}

func (n *noRead) Read(p []byte) (int, error) { n.read = true; return 0, io.EOF }
