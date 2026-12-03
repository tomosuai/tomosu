// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Every install gets its own signing key, kept with its id; an install from
// before signing keeps its id and salt and gains a key.
func TestIdentityHasAStableSigningKey(t *testing.T) {
	st := OpenStore(t.TempDir())
	a, err := st.Identity()
	if err != nil || len(a.SignKey) != ed25519.SeedSize {
		t.Fatalf("%v, key %d bytes", err, len(a.SignKey))
	}
	b, _ := st.Identity()
	if string(a.SignKey) != string(b.SignKey) || a.PublicKey() == "" {
		t.Error("the signing key changes between calls")
	}

	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "cloud"), 0o700)
	os.WriteFile(filepath.Join(dir, "cloud", "install.json"), []byte(`{"install_id":"abc","salt":"AAAAAAAAAAAAAAAAAAAAAA=="}`), 0o600)
	old := OpenStore(dir)
	id, err := old.Identity()
	if err != nil || id.InstallID != "abc" || len(id.SignKey) != ed25519.SeedSize {
		t.Fatalf("an older install must keep its id and gain a key: %+v %v", id, err)
	}
	again, _ := old.Identity()
	if string(again.SignKey) != string(id.SignKey) {
		t.Error("the added key must be kept")
	}
}

// The headers verify against the documented message, and only for the same
// body, install id, time and context.
func TestSignedUploadsVerify(t *testing.T) {
	id, err := OpenStore(t.TempDir()).Identity()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1_800_000_000, 0)
	body := []byte(`{"payload_version":1}`)
	h := id.Signer(SignalsContext, func() time.Time { return at })(body)
	pub, err1 := base64.StdEncoding.DecodeString(h[HeaderInstallKey])
	sig, err2 := base64.StdEncoding.DecodeString(h[HeaderSignature])
	ts, err3 := strconv.ParseInt(h[HeaderTimestamp], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || ts != at.Unix() || h[HeaderInstallKey] != id.PublicKey() {
		t.Fatalf("headers %v", h)
	}
	if !ed25519.Verify(pub, SignedMessage(SignalsContext, ts, id.InstallID, body), sig) {
		t.Fatal("the signature does not verify")
	}
	for name, msg := range map[string][]byte{
		"other body":    SignedMessage(SignalsContext, ts, id.InstallID, []byte(`{"payload_version":2}`)),
		"other install": SignedMessage(SignalsContext, ts, "someone-else", body),
		"other time":    SignedMessage(SignalsContext, ts+1, id.InstallID, body),
		"other context": SignedMessage("pri-v1", ts, id.InstallID, body),
	} {
		if ed25519.Verify(pub, msg, sig) {
			t.Errorf("%s: the signature must not verify", name)
		}
	}
	if (Identity{InstallID: "x"}).Signer(SignalsContext, time.Now) != nil {
		t.Error("no key, no signer")
	}
}

// A learning-signals upload arrives with the three headers, signed over the
// exact bytes received, under the install id inside the body.
func TestSignalsUploadIsSigned(t *testing.T) {
	var ok bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var in struct {
			InstallID string `json:"install_id"`
		}
		_ = json.Unmarshal(body, &in)
		pub, _ := base64.StdEncoding.DecodeString(r.Header.Get(HeaderInstallKey))
		sig, _ := base64.StdEncoding.DecodeString(r.Header.Get(HeaderSignature))
		ts, _ := strconv.ParseInt(r.Header.Get(HeaderTimestamp), 10, 64)
		ok = r.URL.Path == "/api/v1/signals" && len(pub) == ed25519.PublicKeySize &&
			ed25519.Verify(pub, SignedMessage(SignalsContext, ts, in.InstallID, body), sig)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	l, st := newLink(t, srv, Options{})
	if _, err := st.Identity(); err != nil {
		t.Fatal(err)
	}
	if err := l.SendSignals(context.Background(), map[string]any{"payload_version": 1, "install_id": "a-system-key-not-the-install-id"}, "test"); err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Error("the upload was not signed as the signing contract describes")
	}
}
