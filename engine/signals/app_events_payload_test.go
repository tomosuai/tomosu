// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package signals

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/tomosuai/tomosu/engine/appcontract"
	"github.com/tomosuai/tomosu/engine/appsvc"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// app serve, with --events-url set, sends what it did to that address.
// docs/PRIVACY.md says the events carry event names, installation, account
// and repository ids and names, pull request numbers and a few fixed detail
// keys, and never a person: no sender or commenter login, no comment text.
// This drives the real service (webhooks in, events out) with a sender
// named jane-doe whose comments hold "secret words", and checks neither
// reaches the sink.
func TestAppEventsCarryNoPerson(t *testing.T) {
	const (
		person     = "jane-doe"
		secret     = "secret words"
		hookSecret = "hook-secret"
		sinkToken  = "sink-token"
	)
	// The event sink.
	var (
		mu     sync.Mutex
		bodies [][]byte
	)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+sinkToken {
			t.Errorf("sink Authorization %q", r.Header.Get("Authorization"))
		}
	}))
	defer sink.Close()

	// GitHub, as far as a command needs it: tokens, the sender's access,
	// the pull request, the reaction, replies and the workflow dispatch.
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/access_tokens"):
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"token":"ghs_x","expires_at":"2030-01-01T00:00:00Z"}`)
		case p == "/repos/acme/shop/collaborators/"+person+"/permission":
			io.WriteString(w, `{"permission":"write","role_name":"write"}`)
		case p == "/repos/acme/shop/pulls/17":
			io.WriteString(w, `{"number":17,"head":{"ref":"feature","repo":{"full_name":"acme/shop"}}}`)
		case strings.HasSuffix(p, "/reactions"), strings.HasSuffix(p, "/comments"):
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"id":1}`)
		case p == "/repos/acme/shop/actions/workflows/"+appcontract.WorkflowFile+"/dispatches":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := appsvc.New(appsvc.Config{
		AppID: "4242", PrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		WebhookSecret: []byte(hookSecret), DataDir: t.TempDir(), GitHubAPI: gh.URL, Issuer: gh.URL, Audience: "https://app.example.test",
		EventsURL: sink.URL + "/events", EventsToken: sinkToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()

	n := 0
	send := func(event string, payload map[string]any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		m := hmac.New(sha256.New, []byte(hookSecret))
		m.Write(b)
		n++
		req, _ := http.NewRequest(http.MethodPost, hs.URL+"/webhook", bytes.NewReader(b))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-GitHub-Delivery", fmt.Sprint("d-", n))
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode/100 != 2 {
			t.Fatalf("%s: %d", event, res.StatusCode)
		}
	}
	sender := map[string]any{"login": person, "id": 5150, "type": "User", "name": "Jane Doe", "email": "jane@example.test"}
	inst := map[string]any{"id": 7, "account": map[string]any{"login": "acme", "id": 11, "type": "Organization"}, "repository_selection": "selected"}
	repo := map[string]any{"id": 101, "full_name": "acme/shop", "default_branch": "main",
		"owner": map[string]any{"login": "acme", "id": 11, "type": "Organization"}}
	cmd := "/" + brand.ProductName
	comment := func(body string) map[string]any {
		return map[string]any{"action": "created",
			"issue":      map[string]any{"number": 17, "pull_request": map[string]any{"url": "x"}, "user": sender, "title": secret},
			"comment":    map[string]any{"id": 555, "body": body, "user": sender},
			"repository": repo, "installation": map[string]any{"id": 7}, "sender": sender}
	}

	send("installation", map[string]any{"action": "created", "installation": inst, "sender": sender,
		"repositories": []any{map[string]any{"id": 101, "full_name": "acme/shop"}}})
	send("installation_repositories", map[string]any{"action": "added", "installation": inst, "sender": sender,
		"repositories_added": []any{map[string]any{"id": 102, "full_name": "acme/api"}}, "repositories_removed": []any{}})
	send("issue_comment", comment(cmd+" fix all\n"+secret))
	send("issue_comment", comment(cmd+" "+secret))
	send("check_run", map[string]any{"action": "requested_action",
		"check_run":        map[string]any{"app": map[string]any{"id": 4242}, "pull_requests": []any{map[string]any{"number": 17}}},
		"requested_action": map[string]any{"identifier": appcontract.ActionFixAll},
		"repository":       repo, "installation": map[string]any{"id": 7}, "sender": sender})
	if err := srv.Close(); err != nil { // waits for the commands, then sends the events
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	var names []string
	for _, b := range bodies {
		for _, never := range []string{person, "5150", "Jane", "jane@", secret, "ghs_x", sinkToken} {
			if bytes.Contains(b, []byte(never)) {
				t.Errorf("an event batch holds %q: %s", never, b)
			}
		}
		var batch struct {
			Events []map[string]any `json:"events"`
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&batch); err != nil {
			t.Fatalf("batch: %v: %s", err, b)
		}
		for _, ev := range batch.Events {
			var ks []string
			for k := range ev {
				ks = append(ks, k)
			}
			sort.Strings(ks)
			if strings.Join(ks, ",") != "account,at,detail,event,installation_id,pr,repository" {
				t.Errorf("event keys %v", ks)
			}
			for k := range ev["detail"].(map[string]any) {
				if !slices.Contains(appcontract.DetailKeys, k) {
					t.Errorf("detail key %q", k)
				}
			}
			names = append(names, ev["event"].(string))
		}
	}
	sort.Strings(names)
	want := []string{appcontract.EventCommandDispatched, appcontract.EventCommandRefused, appcontract.EventFixAllDispatched,
		appcontract.EventInstallationCreated, appcontract.EventRepositoriesAdded}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("events %v, want %v", names, want)
	}
}
