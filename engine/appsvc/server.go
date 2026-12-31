// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package appsvc is the GitHub App service (`app serve`). It never sees
// code: it receives the app's webhooks, keeps which accounts and
// repositories the app is installed on, and hands a workflow run a
// short-lived installation token for its own repository only, after
// checking the run's GitHub Actions OIDC token. Every scan and fix runs in
// the repository owner's own runner with that token.
//
// The service is generic and self-hostable: the app, the GitHub address and
// the OIDC issuer and audience are all configuration.
package appsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
)

// DefaultIssuer is GitHub Actions' OIDC issuer on github.com.
const DefaultIssuer = "https://token.actions.githubusercontent.com"

// Config is what the service needs. AppID, PrivateKeyPEM, WebhookSecret and
// Audience are required.
type Config struct {
	// AppID is the app's numeric id, or its client id.
	AppID         string
	PrivateKeyPEM string
	WebhookSecret []byte
	DataDir       string
	// GitHubAPI is the REST API address (default https://api.github.com;
	// https://HOST/api/v3 on GitHub Enterprise Server).
	GitHubAPI string
	// Issuer is the OIDC issuer (default DefaultIssuer). Audience is what
	// workflows request their token for; tokens for anything else are refused.
	Issuer   string
	Audience string
	// TrustProxy takes the client address for rate limiting from the last
	// X-Forwarded-For entry (behind a reverse proxy that sets it).
	TrustProxy bool
	// TokenRate and TokenBurst limit POST /token per client address
	// (default 30 a minute, bursts of 10).
	TokenRate, TokenBurst int

	// SetupPRLimit is how many repositories of one installation event get
	// a setup pull request; 0 turns setup pull requests off.
	SetupPRLimit int
	// WorkflowRef is the tag (or branch, or commit) of the reusable
	// workflow the setup pull request's workflow calls (default
	// DefaultWorkflowRef).
	WorkflowRef string
	// BadgeBaseURL is where PRI badges are served
	// (<base>/badge/OWNER/REPO.svg, <base>/report/OWNER/REPO), for the
	// badge line the setup pull request offers. Empty leaves the line out.
	BadgeBaseURL string
	// DocsURL is linked from the setup pull request and from replies to
	// commands. Empty: the replies name the docs without a link.
	DocsURL string

	// EventsURL is where the service sends what it did (events.go): empty
	// sends nothing. https, or http to this machine only. EventsToken is
	// the bearer token sent with each batch; required with EventsURL.
	EventsURL   string
	EventsToken string
	// eventsTune shortens the sink's limits (tests); nil is the default.
	eventsTune *eventsTuning

	Log *log.Logger
	// HTTP is the client for GitHub and the issuer (tests).
	HTTP *http.Client
	Now  func() time.Time
}

// Validate reports the first missing or unusable setting.
func (c *Config) Validate() error {
	switch {
	case len(c.WebhookSecret) == 0:
		return errors.New("no webhook secret: the service refuses to accept unsigned webhooks")
	case strings.TrimSpace(c.Audience) == "":
		return errors.New("no OIDC audience: without one, any workflow's token for any service would be accepted")
	case strings.TrimSpace(c.AppID) == "":
		return errors.New("no GitHub App id")
	case strings.TrimSpace(c.PrivateKeyPEM) == "":
		return errors.New("no GitHub App private key")
	case c.DataDir == "":
		return errors.New("no data directory")
	}
	if _, err := c.app().JWT(time.Now()); err != nil {
		return fmt.Errorf("GitHub App private key: %w", err)
	}
	if c.SetupPRLimit < 0 {
		return errors.New("the setup pull request limit cannot be negative (0 turns setup pull requests off)")
	}
	if c.WorkflowRef != "" && !validRef(c.WorkflowRef) {
		return fmt.Errorf("workflow ref %q is not a tag, branch or commit name", c.WorkflowRef)
	}
	for name, u := range map[string]string{"GitHub API address": c.GitHubAPI, "OIDC issuer": c.Issuer,
		"badge base URL": c.BadgeBaseURL, "docs URL": c.DocsURL} {
		if u == "" {
			continue
		}
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return fmt.Errorf("%s %q is not an http(s) address", name, u)
		}
	}
	if c.EventsURL != "" {
		if err := validEventsURL(c.EventsURL); err != nil {
			return err
		}
		if err := validEventsToken(c.EventsToken); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) app() *ghapp.App {
	id := strings.TrimSpace(c.AppID)
	a := &ghapp.App{PEM: c.PrivateKeyPEM, API: c.GitHubAPI}
	if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > 0 {
		a.ID = n
	} else {
		a.ClientID = id
	}
	return a
}

// Server is the service.
type Server struct {
	cfg      Config
	store    *Store
	verifier *Verifier
	gh       *ghapp.Client
	app      *ghapp.App
	limit    *limiter
	queue    *workQueue
	// toldNoWorkflow are the pull requests already told that the workflow
	// is missing or out of date: each is told once.
	toldNoWorkflow *pullSet
	// events is the event sink; nil when Config.EventsURL is empty.
	events    *eventSink
	closeOnce sync.Once
	closeErr  error
}

// New checks cfg and opens the store.
func New(cfg Config) (*Server, error) {
	if cfg.Issuer == "" {
		cfg.Issuer = DefaultIssuer
	}
	if cfg.GitHubAPI == "" {
		cfg.GitHubAPI = ghapp.DefaultHosts.API
	}
	cfg.GitHubAPI = strings.TrimRight(cfg.GitHubAPI, "/")
	cfg.BadgeBaseURL = strings.TrimRight(strings.TrimSpace(cfg.BadgeBaseURL), "/")
	cfg.DocsURL = strings.TrimSpace(cfg.DocsURL)
	cfg.EventsURL = strings.TrimSpace(cfg.EventsURL)
	if cfg.WorkflowRef == "" {
		cfg.WorkflowRef = DefaultWorkflowRef
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.TokenRate <= 0 {
		cfg.TokenRate = 30
	}
	if cfg.TokenBurst <= 0 {
		cfg.TokenBurst = 10
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	hc = safehttp.Guard(hc)
	store, err := OpenStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	gh := ghapp.NewClient(ghapp.HostsFor(cfg.GitHubAPI, ""))
	gh.HTTP = hc
	s := &Server{
		cfg: cfg, store: store, gh: gh, app: cfg.app(),
		verifier:       &Verifier{Issuer: cfg.Issuer, Audience: cfg.Audience, HTTP: hc, Now: cfg.Now},
		limit:          newLimiter(cfg.TokenRate, cfg.TokenBurst, cfg.Now),
		toldNoWorkflow: newPullSet(maxRepliedPulls),
	}
	s.queue = newWorkQueue(defaultWorkers, defaultQueueSize, s.logf)
	if cfg.EventsURL != "" {
		tune := defaultEventsTuning()
		if cfg.eventsTune != nil {
			tune = *cfg.eventsTune
		}
		s.events = newEventSink(cfg.EventsURL, cfg.EventsToken, cfg.HTTP, s.logf, tune)
	}
	return s, nil
}

// Store is the installations store.
func (s *Server) Store() *Store { return s.store }

// Close lets queued work finish (up to 30 seconds), sends the events left
// (up to 5 seconds more), then closes the store. Calling it again does
// nothing.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.queue.close(drainGrace)
		if s.events != nil {
			s.events.close()
		}
		s.closeErr = s.store.Close()
	})
	return s.closeErr
}

func (s *Server) now() time.Time { return s.cfg.Now() }

func (s *Server) logf(format string, a ...any) {
	if s.cfg.Log != nil {
		s.cfg.Log.Printf(format, a...)
	}
}

// Handler serves POST /webhook, POST /token and GET /healthz.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/webhook", s.handleWebhook)
	mux.HandleFunc("/token", s.handleToken)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "GET only")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { writeError(w, http.StatusNotFound, "not found") })
	return mux
}

// Serve answers on ln until ctx ends, then stops taking requests, lets
// those in flight finish (up to 15 seconds), and lets queued work that calls
// GitHub back finish (up to 30 seconds more).
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := srv.Shutdown(sctx)
	if e := <-errc; e != nil && !errors.Is(e, http.ErrServerClosed) && err == nil {
		err = e
	}
	s.queue.close(drainGrace)
	return err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
