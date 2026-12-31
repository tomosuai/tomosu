// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package apprun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/appcontract"
)

// Env is what GitHub Actions says about the run.
type Env struct {
	Actions     bool
	EventName   string
	EventPath   string
	Repo        string // owner/name
	SHA         string
	RefName     string
	RefType     string
	StepSummary string
	APIURL      string
	ServerURL   string
}

// EnvFrom reads GitHub Actions' environment.
func EnvFrom(getenv func(string) string) Env {
	return Env{Actions: getenv("GITHUB_ACTIONS") == "true", EventName: getenv("GITHUB_EVENT_NAME"), EventPath: getenv("GITHUB_EVENT_PATH"),
		Repo: getenv("GITHUB_REPOSITORY"), SHA: getenv("GITHUB_SHA"), RefName: getenv("GITHUB_REF_NAME"), RefType: getenv("GITHUB_REF_TYPE"),
		StepSummary: getenv("GITHUB_STEP_SUMMARY"), APIURL: getenv("GITHUB_API_URL"), ServerURL: getenv("GITHUB_SERVER_URL")}
}

// Event is the part of the run's event payload app run reads.
type Event struct {
	Repository struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repository"`
	PullRequest *Pull          `json:"pull_request"`
	Inputs      map[string]any `json:"inputs"`
}

// maxEvent is GitHub's limit on a webhook payload, which the event file is.
const maxEvent = 25 << 20

// ReadEvent reads the event payload file ("" or missing: an empty event).
func ReadEvent(path string) (*Event, error) {
	var e Event
	if path == "" {
		return &e, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return &e, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxEvent))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return &e, nil
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, fmt.Errorf("the event payload %s is not JSON: %w", path, err)
	}
	return &e, nil
}

// Dispatch is a workflow_dispatch run's request: what the app's button or a
// /<product> command asked for.
type Dispatch struct {
	Command     string // appcontract.CommandRescan, CommandFix or CommandExplain
	PR          int    // 0: none (a run started by hand)
	Finding     string // a finding id, or appcontract.FindingAll (fix)
	RequestedBy string // a GitHub login, "" when not given or not one
}

func input(in map[string]any, k string) string {
	switch v := in[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

// Dispatch reads and checks a workflow_dispatch event's inputs.
func (e *Event) Dispatch() (Dispatch, error) {
	d := Dispatch{Command: strings.ToLower(input(e.Inputs, appcontract.InputCommand)),
		Finding: strings.ToLower(input(e.Inputs, appcontract.InputFinding))}
	if d.Command == "" {
		d.Command = appcontract.CommandRescan
	}
	if !appcontract.KnownCommand(d.Command) {
		return d, fmt.Errorf("unknown command %q: use %s", d.Command, appcontract.ListCommands())
	}
	if pr := strings.TrimPrefix(input(e.Inputs, appcontract.InputPR), "#"); pr != "" {
		n, err := strconv.Atoi(pr)
		if err != nil || n <= 0 {
			return d, fmt.Errorf("pr %q is not a pull request number", pr)
		}
		d.PR = n
	}
	if d.Finding != "" && d.Finding != appcontract.FindingAll && !appcontract.FindingID.MatchString(d.Finding) {
		return d, fmt.Errorf("finding %q is not a finding id", d.Finding)
	}
	switch {
	case d.Command != appcontract.CommandRescan && d.PR == 0:
		return d, fmt.Errorf("%s needs a pull request number (pr)", d.Command)
	case d.Command == appcontract.CommandFix && d.Finding == "":
		return d, fmt.Errorf("%s needs a finding id, or %s", appcontract.CommandFix, appcontract.FindingAll)
	case d.Command == appcontract.CommandExplain && (d.Finding == "" || d.Finding == appcontract.FindingAll):
		return d, fmt.Errorf("%s needs one finding id", appcontract.CommandExplain)
	}
	if by := strings.TrimPrefix(input(e.Inputs, appcontract.InputRequestedBy), "@"); appcontract.Login.MatchString(by) {
		d.RequestedBy = by
	}
	return d, nil
}

// ── The app service's token ──────────────────────────────────────────────────

// TokenReply is the app service's answer to POST /token.
type TokenReply struct {
	Token       string            `json:"token"`
	Repository  string            `json:"repository"`
	Permissions map[string]string `json:"permissions"`
}

// TokenError is the app service refusing a token (or being unreachable,
// Status 0). It holds the service's reason, never a token.
type TokenError struct {
	Status int
	Reason string
}

func (e *TokenError) Error() string {
	if e.Status == 0 {
		return "the app service could not be reached: " + e.Reason
	}
	return fmt.Sprintf("the app service refused a token (HTTP %d): %s", e.Status, e.Reason)
}

// AppToken trades the run's OIDC token (for the app service's audience) for
// an installation token for step (appcontract.StepScan or StepFix).
func AppToken(ctx context.Context, hc *http.Client, appURL, oidc, step string) (TokenReply, error) {
	body, _ := json.Marshal(map[string]string{"step": step})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(appURL, "/")+"/token", bytes.NewReader(body))
	if err != nil {
		return TokenReply{}, err
	}
	req.Header.Set("Authorization", "Bearer "+oidc)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return TokenReply{}, &TokenError{Reason: err.Error()}
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		return TokenReply{}, &TokenError{Status: resp.StatusCode, Reason: firstNonEmpty(e.Error, http.StatusText(resp.StatusCode))}
	}
	var r TokenReply
	if err := json.Unmarshal(data, &r); err != nil || r.Token == "" {
		return TokenReply{}, &TokenError{Status: resp.StatusCode, Reason: "the answer held no token"}
	}
	return r, nil
}
