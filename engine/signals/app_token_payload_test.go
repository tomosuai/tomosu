// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package signals

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/appcontract"
	"github.com/tomosuai/tomosu/engine/apprun"
)

// app run asks the GitHub App service (app_url, the build's Tomosu address by
// default) for an installation token. docs/PRIVACY.md says it sends the
// run's OIDC token and the step, nothing else: no repository content, no
// findings, no install id. This drives the real request (apprun.AppToken)
// and pins its body to exactly {"step": "<scan|fix>"}.
func TestAppTokenRequestHoldsOnlyTheStep(t *testing.T) {
	const oidc = "oidc-token-for-the-app-service"
	for _, step := range []string{appcontract.StepScan, appcontract.StepFix} {
		var raw []byte
		var req *http.Request
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ = io.ReadAll(r.Body)
			req = r
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "ghs_x", "repository": "o/r"})
		}))
		if _, err := apprun.AppToken(context.Background(), srv.Client(), srv.URL+"/", oidc, step); err != nil {
			srv.Close()
			t.Fatalf("%s: %v", step, err)
		}
		srv.Close()

		if want := `{"step":"` + step + `"}`; string(raw) != want {
			t.Errorf("%s: body %s, want exactly %s", step, raw, want)
		}
		var keys map[string]any
		if err := json.Unmarshal(raw, &keys); err != nil || len(keys) != 1 || keys["step"] != step {
			t.Errorf("%s: body keys %v (%v)", step, keys, err)
		}
		if req.Method != http.MethodPost || req.URL.Path != "/token" || req.URL.RawQuery != "" {
			t.Errorf("%s: %s %s", step, req.Method, req.URL)
		}
		if got := req.Header.Get("Authorization"); got != "Bearer "+oidc {
			t.Errorf("%s: Authorization %q", step, got)
		}
		// Only the headers Go and the request itself need: no install id,
		// no version, nothing that names the machine or the user.
		allowed := map[string]bool{"Authorization": true, "Content-Type": true, "Accept": true, "Accept-Encoding": true,
			"User-Agent": true, "Content-Length": true}
		var extra []string
		for h := range req.Header {
			if !allowed[h] {
				extra = append(extra, h)
			}
		}
		sort.Strings(extra)
		if len(extra) > 0 {
			t.Errorf("%s: extra headers %s", step, strings.Join(extra, ", "))
		}
	}
}
