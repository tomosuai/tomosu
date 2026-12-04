// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package prorules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Request is what the engine asks the cloud for.
type Request struct {
	InstallKey string `json:"install_public_key"`
	Have       string `json:"have_version,omitempty"`
}

// Answers the cloud gives.
const (
	AnswerOK          = "ok"           // a new envelope follows
	AnswerCurrent     = "current"      // the engine already has the latest
	AnswerNotEntitled = "not_entitled" // the account has no Pro plan
	// AnswerInstallLimit: the license key already serves its maximum number of engines. Only requests made with a
	// license key can get it.
	AnswerInstallLimit = "install_limit"
)

// Response is the cloud's answer.
type Response struct {
	Status   string    `json:"status"`
	Envelope *Envelope `json:"envelope,omitempty"`
	Message  string    `json:"message,omitempty"`
	// MaxInstalls comes with AnswerInstallLimit.
	MaxInstalls int `json:"max_installs,omitempty"`
}

// Fetcher asks the cloud, with the signed-in account.
type Fetcher func(ctx context.Context, req Request) (Response, error)

// Config is the manager's settings.
type Config struct {
	// Dir keeps the install key, the envelope (ciphertext) and the status.
	Dir     string
	Keyring bundle.Keyring
	// AllowReadable accepts the signed-but-readable format (development
	// and testing with the owner's own account only).
	AllowReadable bool
	// Fetch asks the cloud; Entitled says someone with a Pro plan is signed in.
	Fetch    Fetcher
	Entitled func() bool
	// Apply puts the Pro rules in use (nil takes them out); called from
	// Load and Refresh.
	Apply func(checks []*rules.Check, version string)
	// ApplyPrompts puts the Pro prompts the package carries in use (nil takes them out), alongside Apply. Optional.
	ApplyPrompts func(prompts map[string]string)
	// Source names how the engine is entitled ("sign-in" or "license key"), for the status; optional.
	Source func() string
	Now    func() time.Time
}

// Status is what the console shows: never any detection logic.
type Status struct {
	Entitled  bool      `json:"entitled"`
	Active    bool      `json:"active"`
	Format    string    `json:"format,omitempty"`
	Version   string    `json:"version,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	Checks    int       `json:"checks"`
	// Prompts is how many Pro prompts are in use (never their names' text or content beyond the count).
	Prompts   int        `json:"prompts"`
	Source    string     `json:"source,omitempty"`
	Rules     []RuleInfo `json:"rules,omitempty"`
	LastCheck time.Time  `json:"last_check,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// Manager keeps the Pro rules current.
type Manager struct {
	cfg     Config
	mu      sync.Mutex
	st      Status
	trigger chan struct{}
	running sync.Mutex
}

// New makes a manager; call Load once at start.
func New(cfg Config) *Manager {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Manager{cfg: cfg, trigger: make(chan struct{}, 1)}
}

func (m *Manager) envelopePath() string { return filepath.Join(m.cfg.Dir, "envelope.json") }

// Load opens the kept envelope, if any, so Pro works offline after a
// restart until it expires.
func (m *Manager) Load() error {
	b, err := os.ReadFile(m.envelopePath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var e Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		return m.fail(err)
	}
	return m.use(&e)
}

func (m *Manager) use(e *Envelope) error {
	key, err := LoadOrCreateKey(m.cfg.Dir)
	if err != nil {
		return m.fail(err)
	}
	b, prompts, err := OpenWithPrompts(m.cfg.Keyring, e, key, m.cfg.Now(), m.cfg.AllowReadable)
	if err != nil {
		if errors.Is(err, ErrExpired) {
			m.takeOut()
		}
		m.mu.Lock()
		m.st.Active = false
		m.mu.Unlock()
		return m.fail(err)
	}
	checks := ProChecks(b)
	if m.cfg.Apply != nil {
		m.cfg.Apply(checks, e.Manifest.Version)
	}
	if m.cfg.ApplyPrompts != nil {
		m.cfg.ApplyPrompts(prompts)
	}
	m.mu.Lock()
	m.st.Prompts = len(prompts)
	m.st.Active, m.st.Format, m.st.Version = true, e.Format, e.Manifest.Version
	m.st.CreatedAt, m.st.ExpiresAt, m.st.Checks, m.st.Rules = e.Manifest.CreatedAt, e.Manifest.ExpiresAt, len(checks), e.Manifest.Rules
	m.st.LastError = ""
	m.mu.Unlock()
	return nil
}

// takeOut stops using the Pro rules and prompts (at expiry).
func (m *Manager) takeOut() {
	if m.cfg.Apply != nil {
		m.cfg.Apply(nil, "")
	}
	if m.cfg.ApplyPrompts != nil {
		m.cfg.ApplyPrompts(nil)
	}
	m.mu.Lock()
	m.st.Prompts = 0
	m.mu.Unlock()
}

func (m *Manager) fail(err error) error {
	m.mu.Lock()
	m.st.LastError = err.Error()
	m.mu.Unlock()
	return err
}

// Refresh asks the cloud for newer Pro rules and puts them in use. Without
// a Pro sign-in it does nothing and the rules already in use keep working
// until they expire.
func (m *Manager) Refresh(ctx context.Context) error {
	if !m.running.TryLock() {
		return nil
	}
	defer m.running.Unlock()
	entitled := m.cfg.Entitled != nil && m.cfg.Entitled()
	m.mu.Lock()
	m.st.Entitled = entitled
	m.st.LastCheck = m.cfg.Now()
	have := m.st.Version
	if !m.st.Active {
		have = ""
	}
	m.mu.Unlock()
	if !entitled || m.cfg.Fetch == nil {
		// Expired rules stop even with nobody signed in.
		if m.expired() {
			m.takeOut()
			m.mu.Lock()
			m.st.Active = false
			m.mu.Unlock()
		}
		return nil
	}
	key, err := LoadOrCreateKey(m.cfg.Dir)
	if err != nil {
		return m.fail(err)
	}
	resp, err := m.cfg.Fetch(ctx, Request{InstallKey: key.Public(), Have: have})
	if err != nil {
		return m.fail(err)
	}
	switch resp.Status {
	case AnswerCurrent:
		m.mu.Lock()
		m.st.LastError = ""
		m.mu.Unlock()
		return nil
	case AnswerNotEntitled:
		m.mu.Lock()
		m.st.Entitled = false
		m.mu.Unlock()
		return m.fail(errors.New("this Tomosu cloud account has no Pro plan"))
	case AnswerInstallLimit:
		msg := "this license key is already used by its maximum number of engines"
		if resp.MaxInstalls > 0 {
			msg = fmt.Sprintf("this license key is already used by its maximum of %d engines", resp.MaxInstalls)
		}
		return m.fail(errors.New(msg + "; remove an engine you no longer use from the key in Tomosu cloud, or ask Tomosu to raise the limit"))
	case AnswerOK:
	default:
		return m.fail(errors.New("Tomosu cloud gave an answer this engine does not understand"))
	}
	// Check it opens before keeping it, so a bad envelope never replaces a
	// good one.
	if _, _, err := OpenWithPrompts(m.cfg.Keyring, resp.Envelope, key, m.cfg.Now(), m.cfg.AllowReadable); err != nil {
		return m.fail(err)
	}
	b, _ := json.Marshal(resp.Envelope)
	if err := os.MkdirAll(m.cfg.Dir, 0o700); err != nil {
		return m.fail(err)
	}
	if err := writeAtomic(m.envelopePath(), b, 0o600); err != nil {
		return m.fail(err)
	}
	return m.use(resp.Envelope)
}

func (m *Manager) expired() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st.Active && !m.cfg.Now().Before(m.st.ExpiresAt)
}

// Status is a copy of the current state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.st
	st.Rules = append([]RuleInfo(nil), m.st.Rules...)
	if m.cfg.Entitled != nil {
		st.Entitled = m.cfg.Entitled()
	}
	if m.cfg.Source != nil {
		st.Source = m.cfg.Source()
	}
	return st
}

// Trigger asks Run to refresh soon (after a sign-in, or from the console).
func (m *Manager) Trigger() {
	select {
	case m.trigger <- struct{}{}:
	default:
	}
}

// Run refreshes once shortly after start, on every Trigger and every
// interval (daily by default), until ctx ends. A failure keeps the rules in
// use until they expire.
func (m *Manager) Run(ctx context.Context, first, every time.Duration, logf func(string, ...any)) {
	if every <= 0 {
		every = 24 * time.Hour
	}
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.trigger:
		case <-t.C:
			t.Reset(every)
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := m.Refresh(rctx); err != nil && logf != nil {
			logf("pro rules: %v", err)
		}
		cancel()
	}
}
