// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package cloudclient is the engine's link to Tomosu cloud.
//
// It is outbound HTTPS only: the engine calls the cloud, the cloud never calls
// the engine. The link can go straight out, through a proxy (cloud.proxy or the
// usual HTTPS_PROXY variables), and through a gateway with a private certificate
// authority (cloud.ca_file). A sign-in token is only ever sent to the address it
// was issued by, over https (http is accepted for localhost development).
//
// The learning signals are sent with no sign-up, while cloud.channels.signals
// is on (the default); everything else needs a person to sign up or turn it on.
// With the link off (cloud.enabled: false, `cloud off`), nothing is sent.
// Nothing here can delay findings: every call is time-boxed and its failure is
// recorded, not raised.
package cloudclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudlink"
	"github.com/tomosuai/tomosu/engine/pri"
)

// Failure kinds, for errors.Is.
var (
	// ErrNotConfigured: there is no real cloud address yet (the build's placeholder ends in .invalid).
	ErrNotConfigured = errors.New("Tomosu cloud address is not set")
	// ErrAuth: the cloud refused the token (expired, revoked or unknown).
	ErrAuth = errors.New("sign-in was refused by Tomosu cloud")
	// ErrNetwork: the cloud could not be reached.
	ErrNetwork = errors.New("could not reach Tomosu cloud")
	// ErrServer: the cloud answered with an error or something unexpected.
	ErrServer = errors.New("Tomosu cloud returned an error")
	// ErrRejected: the cloud understood the request and refused it (bad or used code, invalid payload).
	ErrRejected = errors.New("Tomosu cloud rejected the request")
)

// Error is a failed call. It never contains a token.
type Error struct {
	Kind   error
	Status int
	Detail string
}

func (e *Error) Error() string {
	s := e.Kind.Error()
	if e.Status != 0 {
		s += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}
func (e *Error) Unwrap() error { return e.Kind }

// Options say where the cloud is and how to reach it.
type Options struct {
	URL     string        // base address; https, or http for localhost
	Proxy   string        // empty: the standard HTTPS_PROXY / HTTP_PROXY / NO_PROXY variables
	CAFile  string        // PEM bundle of extra certificate authorities
	Timeout time.Duration // per request; default 15s
	Version string        // engine version, sent as the User-Agent
	// InstallID is sent as X-Install-Id on every request (the install id the
	// learning signals carry); "" sends no header.
	InstallID string
}

// Client calls Tomosu cloud.
type Client struct {
	base        *url.URL
	http        *http.Client
	ua          string
	installID   string
	maxAttempts int
	// backoff is how long to wait before attempt n+1 (n starts at 1); a test replaces it.
	backoff func(n int) time.Duration
}

// IsPlaceholder reports whether a cloud address is empty or the build's
// placeholder (a host ending in .invalid), i.e. sign-up is not open yet.
func IsPlaceholder(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err != nil || u.Host == "" || strings.HasSuffix(strings.ToLower(u.Hostname()), ".invalid")
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// NewClient builds a client. It fails when the address is missing, a placeholder or
// not https (outside localhost), or when the CA file or proxy is unusable, so
// a misconfiguration is reported once, at start, with the setting to fix.
func NewClient(o Options) (*Client, error) {
	raw := strings.TrimRight(strings.TrimSpace(o.URL), "/")
	if IsPlaceholder(raw) {
		return nil, ErrNotConfigured
	}
	u, _ := url.Parse(raw)
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, fmt.Errorf("cloud.url %q must use https (http is accepted only for localhost), because the sign-in token travels on it", raw)
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}

	tr, err := newTransport(o)
	if err != nil {
		return nil, err
	}

	ua := "tomosu-engine"
	if o.Version != "" {
		ua += "/" + o.Version
	}
	return &Client{
		base: u, ua: ua, installID: strings.TrimSpace(o.InstallID), maxAttempts: 3,
		http: &http.Client{
			Transport: tr, Timeout: o.Timeout,
			// The API never redirects; following one could carry the token to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		backoff: func(n int) time.Duration {
			d := time.Duration(500*(1<<(n-1))) * time.Millisecond
			return d + time.Duration(rand.Int64N(int64(d/4)+1)) // jitter up to 25%
		},
	}, nil
}

// newTransport builds the transport for cloud.proxy and cloud.ca_file.
func newTransport(o Options) (*http.Transport, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if p := strings.TrimSpace(o.Proxy); p != "" {
		pu, err := url.Parse(p)
		if err != nil || pu.Host == "" {
			return nil, fmt.Errorf("cloud.proxy %q is not a proxy address; use http://proxy.example.com:3128", p)
		}
		tr.Proxy = http.ProxyURL(pu)
	} else {
		tr.Proxy = http.ProxyFromEnvironment
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("cloud.ca_file: %v", err)
		}
		pool, _ := x509.SystemCertPool()
		if pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("cloud.ca_file %s holds no PEM certificate", o.CAFile)
		}
		tlsCfg.RootCAs = pool
	}
	tr.TLSClientConfig = tlsCfg
	// A proxy that refuses the CONNECT is told apart from the cloud refusing
	// (for the link's health counts).
	tr.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%w (%s)", cloudlink.ErrProxy, resp.Status)
		}
		return nil
	}
	return tr, nil
}

// BaseURL is the address calls go to.
func (c *Client) BaseURL() string { return c.base.String() }

func (c *Client) do(ctx context.Context, method, path, token string, attempts int, in, out any) error {
	return c.doWith(ctx, method, path, token, attempts, in, out, nil)
}

// doWith is do with extra headers computed from the request body for each
// attempt (sign may be nil): signed uploads get a fresh timestamp on every
// retry.
func (c *Client) doWith(ctx context.Context, method, path, token string, attempts int, in, out any, sign func(body []byte) map[string]string) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	var last error
	for n := 1; ; n++ {
		req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.ua)
		if c.installID != "" {
			req.Header.Set(cloudlink.HeaderInstallID, c.installID)
		}
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if sign != nil {
			for k, v := range sign(body) {
				req.Header.Set(k, v)
			}
		}

		retry := false
		resp, err := c.http.Do(req)
		c.count(ctx, path, resp, err)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return &Error{Kind: ErrNetwork, Detail: ctx.Err().Error()}
			}
			var ue *url.Error
			cause := err
			if errors.As(err, &ue) {
				cause = ue.Err
			}
			last, retry = &Error{Kind: ErrNetwork, Detail: cause.Error()}, true
		default:
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			switch {
			case resp.StatusCode >= 200 && resp.StatusCode < 300:
				if out == nil {
					return nil
				}
				if err := json.Unmarshal(data, out); err != nil {
					return &Error{Kind: ErrServer, Status: resp.StatusCode, Detail: "the answer was not understood"}
				}
				return nil
			case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
				return &Error{Kind: ErrAuth, Status: resp.StatusCode, Detail: detail(data)}
			case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
				last, retry = &Error{Kind: ErrServer, Status: resp.StatusCode, Detail: detail(data)}, true
			case resp.StatusCode >= 300 && resp.StatusCode < 400:
				return &Error{Kind: ErrServer, Status: resp.StatusCode, Detail: "unexpected redirect; check cloud.url (a gateway or proxy may be redirecting)"}
			default:
				return &Error{Kind: ErrRejected, Status: resp.StatusCode, Detail: detail(data)}
			}
		}
		if !retry || n >= attempts {
			return last
		}
		select {
		case <-ctx.Done():
			return &Error{Kind: ErrNetwork, Detail: ctx.Err().Error()}
		case <-time.After(c.backoff(n)):
		}
	}
}

// count records one attempt for the link's health (package cloudlink):
// the channel from the path, the outcome as a code.
func (c *Client) count(ctx context.Context, path string, resp *http.Response, err error) {
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	cloudlink.Record(channelFor(path), err, status)
}

// channelFor is the channel of a cloud route ("" for none).
func channelFor(path string) string {
	p, _, _ := strings.Cut(path, "?")
	switch {
	case p == "/api/v1/signals" || strings.HasPrefix(p, "/api/v1/signals/"):
		return cloudlink.Signals
	case strings.HasPrefix(p, "/api/v1/pri/"):
		return cloudlink.PRI
	case p == "/api/v1/rules/pro" || strings.HasPrefix(p, "/api/v1/rules/pro/"):
		return cloudlink.ProRules
	case p == "/api/v1/team":
		return cloudlink.Team
	case strings.HasPrefix(p, "/api/v1/auth/"):
		return cloudlink.SignIn
	case p == "/api/v1/outcomes" || p == "/api/v1/verdicts":
		return cloudlink.Outcomes
	case strings.HasPrefix(p, "/api/v1/llm/ci-gate"):
		return cloudlink.CIGate
	case p == "/api/v1/llm" || strings.HasPrefix(p, "/api/v1/llm/"):
		return cloudlink.LLM
	}
	return ""
}

// detail pulls a short, safe message out of an error body.
func detail(b []byte) string {
	var j struct {
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(b, &j) == nil {
		s := strings.TrimSpace(j.Message)
		if j.Detail != "" {
			s += ": " + strings.TrimSpace(j.Detail)
		}
		if s != "" {
			return truncate(s, 200)
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Session is what signing in returns.
type exchangeResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	User      struct {
		Email string `json:"email"`
		// Plan and Provider are optional: a cloud that sends them tells the
		// engine the account's plan ("pro", "community") and how the person
		// signed up ("google", "github").
		Plan     string `json:"plan"`
		Provider string `json:"provider"`
		// TeamSalt (base64, optional) is the team's secret behind the team
		// keys of repositories in the learning signals.
		TeamSalt string `json:"team_salt"`
	} `json:"user"`
}

// Account is what signing in tells the engine about the person.
type Account struct {
	Token, Email, Plan, Provider string
	ExpiresAt                    time.Time
	TeamSalt                     []byte
}

// Exchange trades the one-time code from the sign-up redirect (and the PKCE
// verifier that goes with it) for an engine token. It is tried once: a code
// can be used once, so a retry could only fail.
func (c *Client) Exchange(ctx context.Context, code, verifier, installID string) (token, email string, expires time.Time, err error) {
	a, err := c.ExchangeAccount(ctx, code, verifier, installID)
	return a.Token, a.Email, a.ExpiresAt, err
}

// ExchangeAccount is Exchange with everything the cloud says about the account.
func (c *Client) ExchangeAccount(ctx context.Context, code, verifier, installID string) (Account, error) {
	var r exchangeResponse
	err := c.do(ctx, http.MethodPost, "/api/v1/auth/engine/exchange", "", 1,
		map[string]string{"code": code, "verifier": verifier, "install_id": installID}, &r)
	if err != nil {
		return Account{}, err
	}
	if r.Token == "" {
		return Account{}, &Error{Kind: ErrServer, Detail: "the answer held no token"}
	}
	return Account{Token: r.Token, Email: r.User.Email, Plan: r.User.Plan, Provider: r.User.Provider, ExpiresAt: r.ExpiresAt,
		TeamSalt: decodeSalt(r.User.TeamSalt)}, nil
}

// TeamSalt asks for the team's secret behind the team keys of repositories
// (GET /api/v1/team, engine token). A cloud without it answers 404.
func (c *Client) TeamSalt(ctx context.Context, token string) ([]byte, error) {
	var r struct {
		TeamSalt string `json:"team_salt"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/team", token, 1, nil, &r); err != nil {
		return nil, err
	}
	b := decodeSalt(r.TeamSalt)
	if b == nil {
		return nil, &Error{Kind: ErrServer, Detail: "the answer held no team secret"}
	}
	return b, nil
}

// decodeSalt reads a base64 secret of at least 16 bytes, or nil.
func decodeSalt(s string) []byte {
	if s == "" {
		return nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) >= 16 && len(b) <= 128 {
			return b
		}
	}
	return nil
}

// IndexScore is one index of a score.
type IndexScore struct {
	Value   float64 `json:"value"`
	HasData bool    `json:"has_data"`
}

// Score is what the cloud computed for one target.
type Score struct {
	Handle        string                `json:"handle"`
	Kind          string                `json:"kind"`
	PRI           int                   `json:"pri"`
	Band          string                `json:"band"`
	ActiveIndices int                   `json:"active_indices"`
	Indices       map[string]IndexScore `json:"indices"`
	PRIVersion    string                `json:"pri_version"`
	RulesVersion  string                `json:"rules_version,omitempty"`
	ComputedAt    time.Time             `json:"computed_at"`
	MeasuredAt    time.Time             `json:"measured_at"`
	// RulesApplied and RulesTotal are how many scored rules had something to
	// check in the target's code. They come from this engine, not the cloud,
	// and are saved with the score so the card can say what it is based on.
	RulesApplied   int `json:"rules_applied,omitempty"`
	RulesTotal     int `json:"rules_total,omitempty"`
	RulesUncovered int `json:"rules_uncovered,omitempty"`
	// AcceptedPending is how many accepted fixes the score already counts as
	// fixed although their pull requests are not merged yet. From this
	// engine, never sent.
	AcceptedPending int `json:"accepted_pending,omitempty"`
	// History is the last scores, oldest first.
	History []int `json:"history,omitempty"`
}

// PostResult is the cloud's answer to an upload.
type PostResult struct {
	Scores  []Score  `json:"scores"`
	Skipped []string `json:"skipped"`
}

// PostMeasurements uploads measurements. The payload type has no field that
// could hold a name (see package pri).
func (c *Client) PostMeasurements(ctx context.Context, token string, p pri.Payload) (PostResult, error) {
	var r PostResult
	err := c.do(ctx, http.MethodPost, "/api/v1/pri/measurements", token, c.maxAttempts, p, &r)
	return r, err
}

// Scores returns the latest score per target for this install, with a short history.
func (c *Client) Scores(ctx context.Context, token string) ([]Score, error) {
	var r struct {
		Scores []Score `json:"scores"`
	}
	err := c.do(ctx, http.MethodGet, "/api/v1/pri/scores", token, c.maxAttempts, nil, &r)
	return r.Scores, err
}
