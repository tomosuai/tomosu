// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/pri"
)

// ErrNotSignedIn: an action needs a sign-in that does not exist, has expired,
// or was issued by a different cloud address than the one now configured.
var ErrNotSignedIn = errors.New("not signed in to Tomosu cloud")

// Collection is what the engine knows right now, ready to be measured.
type Collection struct {
	Measurements []pri.Measurement
	RulesVersion string
}

// Collector gathers the measurements. It runs in the engine; the link only asks.
type Collector interface {
	Collect(ctx context.Context) (Collection, error)
}

// Config is the link's settings (from the config file's `cloud:` block).
type Config struct {
	Options
	SyncInterval time.Duration // default 1m
	SendPRI      bool          // cloud.channels.pri
	// Settle is how long a sync waits after Trigger, so a burst of changes
	// (a bulk Accept, Auto Fix) goes up as one upload. Default 3s.
	Settle time.Duration
	// Refresh is how long an unchanged upload is skipped before it is sent
	// again anyway. Default 15m.
	Refresh time.Duration
	// LicenseKey (cloud.license_key) fetches the account's Pro rules on an
	// engine nobody signs in to (servers, CI). Used only for Pro rules, and
	// only while nobody is signed in.
	LicenseKey string
	// Off, when set, says why nothing may be sent to the cloud ("" when it
	// may): cloud.enabled false, the per-user `cloud off` switch, or a
	// config that was rejected. It is asked before every call.
	Off func() string
	// InstallKeyOnly (cloud.machine_key: false) makes the install id the
	// cloud sees this install's random id instead of the system key.
	InstallKeyOnly bool
	// BeforeSend is called before every call to the cloud that is not
	// refused (the first-upload notice).
	BeforeSend func()
}

// Status is what the console shows.
type Status struct {
	// Open: a real cloud address is set (not the build's placeholder).
	Open     bool   `json:"open"`
	CloudURL string `json:"cloud_url"`
	SignedIn bool   `json:"signed_in"`
	// Expired: someone signed in, but the sign-in is no longer usable.
	Expired   bool      `json:"expired"`
	Email     string    `json:"email,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	LastSync  time.Time `json:"last_sync,omitempty"`
	LastError string    `json:"last_error,omitempty"`
	Scores    int       `json:"scores"`
	// Enabled is cloud.channels.pri.
	Enabled bool `json:"enabled"`
	// Provider is how the person signed up (google, github); SignedInAt when.
	Provider   string    `json:"provider,omitempty"`
	SignedInAt time.Time `json:"signed_in_at,omitempty"`
	// Plan is the account's plan: what the cloud said, or "pro" for any
	// Tomosu cloud account when it said nothing.
	Plan string `json:"plan,omitempty"`
	// Off says why nothing is sent to the cloud ("" when the link is on).
	Off string `json:"off,omitempty"`
}

type pending struct {
	verifier string
	provider string
	exp      time.Time
}

// Plans.
const (
	PlanPro       = "pro"
	PlanCommunity = "community"
)

// Link ties sign-in, upload and score display together.
type Link struct {
	cfg   Config
	store *Store
	col   Collector

	mu      sync.Mutex
	pending map[string]pending
	trigger chan struct{}
	syncing sync.Mutex
	// lastSent fingerprints the last upload the cloud accepted, and when; an
	// identical one is skipped until Refresh has passed. Guarded by mu;
	// cleared by a failure, a sign-in and a sign-out.
	lastSent   string
	lastSentAt time.Time
	// names maps handles to the kind and name they stand for, from the last
	// measurement. Kept in memory only: the console draws charts with it.
	names map[string][2]string
	// newClient is replaceable in tests.
	newClient func(Options) (*Client, error)
	// The transport for calls made outside this package, built once it
	// can be (a failure is not kept: fixing cloud.ca_file needs no restart).
	trMu sync.Mutex
	tr   *http.Transport
}

// New returns a link. col may be nil (sign-in works, nothing is measured).
func New(cfg Config, store *Store, col Collector) *Link {
	if cfg.SyncInterval <= 0 {
		cfg.SyncInterval = time.Minute
	}
	if cfg.Settle <= 0 {
		cfg.Settle = 3 * time.Second
	}
	if cfg.Refresh <= 0 {
		cfg.Refresh = 15 * time.Minute
	}
	return &Link{cfg: cfg, store: store, col: col, pending: map[string]pending{}, trigger: make(chan struct{}, 1), newClient: NewClient}
}

// CloudURL is the address in use: the configured one, else the build's.
func (l *Link) CloudURL() string {
	if u := strings.TrimRight(strings.TrimSpace(l.cfg.URL), "/"); u != "" {
		return u
	}
	return strings.TrimRight(brand.CloudURL, "/")
}

// Open reports whether a real cloud address is set.
func (l *Link) Open() bool { return !IsPlaceholder(l.CloudURL()) }

// Off says why nothing may be sent to the cloud, "" when it may.
func (l *Link) Off() string {
	if l.cfg.Off == nil {
		return ""
	}
	return l.cfg.Off()
}

// offErr is the error for a call made while the link is off, nil when on.
func (l *Link) offErr() error {
	if why := l.Off(); why != "" {
		return &OffError{Reason: why}
	}
	return nil
}

// Transport is the HTTP transport for calls to the cloud made outside this
// package (the model provider, the CI/CD check): cloud.proxy, cloud.ca_file,
// and refused while the link is off.
func (l *Link) Transport() (http.RoundTripper, error) {
	if err := l.offErr(); err != nil {
		return nil, err
	}
	l.trMu.Lock()
	defer l.trMu.Unlock()
	if l.tr == nil {
		t, err := newTransport(l.cfg.Options)
		if err != nil {
			return nil, err
		}
		l.tr = t
	}
	return l.tr, nil
}

func (l *Link) client() (*Client, error) {
	if err := l.offErr(); err != nil {
		return nil, err
	}
	o := l.cfg.Options
	o.URL = l.CloudURL()
	o.InstallID = l.InstallKey()
	c, err := l.newClient(o)
	if err == nil && l.cfg.BeforeSend != nil {
		l.cfg.BeforeSend()
	}
	return c, err
}

// InstallKey is the id every request to Tomosu cloud carries in the
// X-Install-Id header: the install_id of the learning signals (this
// computer's system key, or the install's random id where there is no usable
// machine id). "" when the install identity cannot be read. A label, not a
// credential.
func (l *Link) InstallKey() string {
	id, err := l.store.Identity()
	if err != nil || id.InstallID == "" {
		return ""
	}
	if l.cfg.InstallKeyOnly {
		return id.InstallID
	}
	return cachedSystemKey(id.InstallID)
}

// The system key is worked out once per install id (on macOS it runs a
// command).
var systemKeys sync.Map

func cachedSystemKey(installID string) string {
	if k, ok := systemKeys.Load(installID); ok {
		return k.(string)
	}
	k, _ := SystemKey(installID)
	systemKeys.Store(installID, k)
	return k
}

func randToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// session returns the sign-in if it is usable now and was issued by the cloud
// address in use. A token is never sent anywhere else.
func (l *Link) session() *Session {
	se := l.store.Session()
	if se == nil || se.CloudURL != l.CloudURL() || !se.ExpiresAt.After(time.Now()) {
		return nil
	}
	return se
}

// ModelAccess is the Tomosu cloud model endpoint (OpenAI chat completions
// format) and the sign-in token, for the "Tomosu free account" model
// provider. It fails when nobody is signed in to this cloud address.
func (l *Link) ModelAccess() (base, token string, err error) {
	if err := l.offErr(); err != nil {
		return "", "", err
	}
	se := l.session()
	if se == nil || se.Token == "" {
		return "", "", errors.New("the Tomosu free account needs a Tomosu cloud sign-in: sign up or sign in on the Profile page, or choose another provider")
	}
	return l.CloudURL() + "/api/v1/llm", se.Token, nil
}

// Start begins a sign-up. provider is "google" or "github"; returnURL is this
// engine's /pri/callback as the browser reaches it. It returns the cloud
// address to send the browser to. The PKCE verifier stays here, in memory.
func (l *Link) Start(provider, returnURL string) (string, error) {
	if provider != "google" && provider != "github" {
		return "", fmt.Errorf("unknown provider %q", provider)
	}
	if !l.Open() {
		return "", ErrNotConfigured
	}
	if why := l.Off(); why != "" {
		return "", fmt.Errorf("sign-in is refused: %s cloud is turned off on this engine (%s); turn it on first (`%s cloud on`, or cloud.enabled: true)", brand.DisplayName, why, brand.BinaryName)
	}
	verifier := randToken(32)
	state := randToken(16)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	l.mu.Lock()
	now := time.Now()
	for k, p := range l.pending {
		if p.exp.Before(now) {
			delete(l.pending, k)
		}
	}
	if len(l.pending) >= 20 {
		l.mu.Unlock()
		return "", errors.New("too many sign-ins in progress; wait a minute and try again")
	}
	l.pending[state] = pending{verifier: verifier, provider: provider, exp: now.Add(10 * time.Minute)}
	l.mu.Unlock()

	q := url.Values{"provider": {provider}, "state": {state}, "challenge": {challenge}, "return": {returnURL}}
	return l.CloudURL() + "/api/v1/auth/engine/start?" + q.Encode(), nil
}

// Complete finishes a sign-up: the browser came back with a code and the state
// Start made. The state is single use.
func (l *Link) Complete(ctx context.Context, state, code string) error {
	l.mu.Lock()
	p, ok := l.pending[state]
	delete(l.pending, state)
	l.mu.Unlock()
	if !ok || p.exp.Before(time.Now()) {
		return errors.New("this sign-up link was not started here or has expired; start again from the PRI card")
	}
	id, err := l.store.Identity()
	if err != nil {
		return err
	}
	c, err := l.client()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*l.cfg.Timeout+5*time.Second)
	defer cancel()
	a, err := c.ExchangeAccount(ctx, code, p.verifier, id.InstallID)
	if err != nil {
		return err
	}
	provider := a.Provider
	if provider == "" {
		provider = p.provider
	}
	if err := l.store.SaveSession(Session{CloudURL: l.CloudURL(), Token: a.Token, Email: a.Email, InstallID: id.InstallID, SignedIn: time.Now().UTC(), ExpiresAt: a.ExpiresAt,
		Provider: provider, Plan: a.Plan, TeamSalt: a.TeamSalt}); err != nil {
		return err
	}
	l.store.LogTransfer(Transfer{What: "Sign-in", By: a.Email, Detail: "The sign-in code from " + firstNonEmptyStr(provider, "the provider") + " and this engine's random install id, to open the account. No code or names."})
	l.forget()
	l.Trigger()
	return nil
}

// TeamSalt is the team's secret behind the team keys of repositories in
// the learning signals: from the sign-in answer, else asked for once.
func (l *Link) TeamSalt(ctx context.Context) ([]byte, error) {
	se := l.session()
	if se == nil {
		return nil, errors.New("not signed in")
	}
	if len(se.TeamSalt) >= 16 {
		return se.TeamSalt, nil
	}
	c, err := l.client()
	if err != nil {
		return nil, err
	}
	return c.TeamSalt(ctx, se.Token)
}

// SignOut forgets the sign-in and the cached scores. Nothing more is sent.
func (l *Link) SignOut() error {
	l.forget()
	return l.store.ClearSession()
}

// forget makes the next sync upload whatever it measures.
func (l *Link) forget() {
	l.mu.Lock()
	l.lastSent = ""
	l.mu.Unlock()
}

// Trigger asks the run loop to sync soon (never blocks).
func (l *Link) Trigger() {
	select {
	case l.trigger <- struct{}{}:
	default:
	}
}

// Status describes the link for the console.
func (l *Link) Status() Status {
	st := Status{Open: l.Open(), CloudURL: l.CloudURL(), Enabled: l.cfg.SendPRI, Off: l.Off()}
	cache := l.store.Scores()
	st.LastSync, st.LastError, st.Scores = cache.LastSync, cache.LastError, len(cache.Scores)
	if raw := l.store.Session(); raw != nil {
		st.Email, st.ExpiresAt, st.Provider, st.SignedInAt = raw.Email, raw.ExpiresAt, raw.Provider, raw.SignedIn
		if l.session() != nil {
			st.SignedIn = true
			st.Plan = raw.Plan
			if st.Plan == "" {
				st.Plan = PlanPro
			}
		} else {
			st.Expired = true
		}
	}
	return st
}

// ScoreFor returns the cloud's score for a repository or service by name. The
// name is turned into its handle here; the cloud never learns it.
func (l *Link) ScoreFor(kind, name string) (Score, bool) { return l.Lookup()(kind, name) }

// Lookup reads the sign-in, this install's identity and the cached scores once
// and returns a lookup by kind and name, so a page with many cards reads the
// files once. Before sign-up, or after the sign-in expires, it finds nothing.
func (l *Link) Lookup() func(kind, name string) (Score, bool) {
	none := func(string, string) (Score, bool) { return Score{}, false }
	if l.session() == nil {
		return none
	}
	id, err := l.store.Identity()
	if err != nil {
		return none
	}
	byHandle := map[string]Score{}
	for _, s := range l.store.Scores().Scores {
		byHandle[s.Handle] = s
	}
	return func(kind, name string) (Score, bool) {
		s, ok := byHandle[pri.Handle(id.Salt, kind, name)]
		return s, ok
	}
}

// Preview is exactly what a sync would send, without sending it.
func (l *Link) Preview(ctx context.Context) (pri.Payload, error) {
	p, _, err := l.measure(ctx)
	return p, err
}

// local is what the engine knows about a target that is shown next to its
// score but never sent.
type local struct {
	rules    pri.Coverage
	accepted int
}

// apply copies the local facts onto the cloud's scores.
func apply(scores []Score, loc map[string]local) {
	for i := range scores {
		c := loc[scores[i].Handle]
		scores[i].RulesApplied, scores[i].RulesTotal, scores[i].RulesUncovered = c.rules.Applied, c.rules.Total, c.rules.Uncovered
		scores[i].AcceptedPending = c.accepted
	}
}

// fingerprint identifies an upload's content, leaving out when it was measured.
func fingerprint(p pri.Payload) string {
	b, _ := json.Marshal(struct {
		R string
		T []pri.TargetPayload
	}{p.RulesVersion, p.Targets})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// measure collects what a sync would send, and per handle what stays here
// (how many rules apply, how many accepted fixes are not merged yet).
func (l *Link) measure(ctx context.Context) (pri.Payload, map[string]local, error) {
	if l.col == nil {
		return pri.Payload{}, nil, errors.New("nothing to measure here")
	}
	id, err := l.store.Identity()
	if err != nil {
		return pri.Payload{}, nil, err
	}
	col, err := l.col.Collect(ctx)
	if err != nil {
		return pri.Payload{}, nil, err
	}
	cov := map[string]local{}
	names := map[string][2]string{}
	for _, m := range col.Measurements {
		names[pri.Handle(id.Salt, m.Kind, m.Name)] = [2]string{m.Kind, m.Name}
		if m.Rules.Total > 0 || m.Accepted > 0 {
			cov[pri.Handle(id.Salt, m.Kind, m.Name)] = local{rules: m.Rules, accepted: m.Accepted}
		}
	}
	l.mu.Lock()
	l.names = names
	l.mu.Unlock()
	return pri.Payload{PayloadVersion: pri.PayloadVersion, EngineVersion: l.cfg.Version, RulesVersion: col.RulesVersion, MeasuredAt: time.Now().UTC().Format(time.RFC3339),
		Targets: pri.BuildPayload(id.Salt, col.Measurements)}, cov, nil
}

func (l *Link) record(mut func(*ScoreCache)) {
	c := l.store.Scores()
	mut(&c)
	_ = l.store.SaveScores(c)
}

// Sync uploads the current measurements and fetches the scores. It does nothing
// unless someone is signed in and the pri channel is on. A failure is recorded
// for the console and returned; it never affects findings. Only one sync runs at a time.
func (l *Link) Sync(ctx context.Context) error {
	if !l.syncing.TryLock() {
		return nil
	}
	defer l.syncing.Unlock()
	if !l.cfg.SendPRI || l.col == nil || l.Off() != "" {
		return nil
	}
	se := l.session()
	if se == nil {
		return ErrNotSignedIn
	}
	c, err := l.client()
	if err != nil {
		l.record(func(c *ScoreCache) { c.LastError = err.Error() })
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*l.cfg.Timeout+10*time.Second)
	defer cancel()

	p, cov, err := l.measure(ctx)
	if err != nil {
		l.record(func(c *ScoreCache) { c.LastError = "could not measure: " + err.Error() })
		return err
	}
	now := time.Now().UTC()
	// Nothing changed since the last upload the cloud took: skip sending it
	// again, which keeps a sync every minute cheap. The scores are still
	// fetched, so a revoked sign-in or a rescoring in the cloud shows.
	fp := fingerprint(p)
	l.mu.Lock()
	same := fp == l.lastSent && now.Sub(l.lastSentAt) < l.cfg.Refresh
	l.mu.Unlock()
	if len(p.Targets) > 0 && !same {
		if _, err := c.PostMeasurements(ctx, se.Token, p); err != nil {
			return l.failed(err)
		}
		l.store.LogTransfer(Transfer{At: now, What: "PRI measurements", Detail: payloadDetail(p.Targets)})
	}
	scores, err := c.Scores(ctx, se.Token)
	if err != nil {
		return l.failed(err)
	}
	apply(scores, cov)
	if !same {
		l.mu.Lock()
		l.lastSent, l.lastSentAt = fp, now
		l.mu.Unlock()
	}
	l.record(func(c *ScoreCache) { *c = ScoreCache{Scores: scores, FetchedAt: now, LastSync: now} })
	_ = l.store.AppendHistory(scores, now)
	return nil
}

func (l *Link) failed(err error) error {
	l.forget()
	msg := err.Error()
	if errors.Is(err, ErrAuth) {
		// The sign-in is no longer valid: forget it so the card offers sign-up again.
		_ = l.store.ClearSession()
		msg = "your Tomosu cloud sign-in expired or was revoked; sign in again from the PRI card"
	}
	l.record(func(c *ScoreCache) { c.LastError = msg })
	return err
}

// Run syncs in the background until ctx ends: once shortly after start, a
// moment after every Trigger (a sign-in, an Accept or Reject, a finished scan),
// and every SyncInterval. It is cheap and silent when nobody has signed in.
func (l *Link) Run(ctx context.Context, first time.Duration, logf func(format string, a ...any)) {
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.trigger:
			// Let a burst of changes settle into one upload.
			wait := time.NewTimer(l.cfg.Settle)
			select {
			case <-ctx.Done():
				wait.Stop()
				return
			case <-wait.C:
			}
			select {
			case <-l.trigger:
			default:
			}
		case <-timer.C:
		}
		if l.session() != nil {
			if err := l.Sync(ctx); err != nil && ctx.Err() == nil && logf != nil {
				logf("tomosu cloud sync: %v", err)
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(l.cfg.SyncInterval)
	}
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Forget drops this engine's cached score and score history of one target
// (kind and name as measured), for a repository removed from the app. The
// next sync no longer measures it, so the cloud stops scoring it too.
func (l *Link) Forget(kind, name string) error {
	id, err := l.store.Identity()
	if err != nil {
		return nil // never set up: nothing kept
	}
	h := pri.Handle(id.Salt, kind, name)
	l.record(func(c *ScoreCache) {
		kept := c.Scores[:0]
		for _, s := range c.Scores {
			if s.Handle != h {
				kept = append(kept, s)
			}
		}
		c.Scores = kept
	})
	return l.store.ForgetHandle(h)
}
