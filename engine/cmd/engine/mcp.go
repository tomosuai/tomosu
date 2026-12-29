// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/mcp"
)

// runMCP serves the engine to an AI assistant over the Model Context
// Protocol (docs/mcp.md):
//
//	tomosu mcp                      stdio; the engine runs inside this process
//	tomosu mcp --engine URL         stdio; talk to a running engine instead
//	tomosu mcp --http ADDR          the same tools over HTTP, for a team
//	tomosu mcp install CLIENT       write an assistant's settings
//
// Every tool runs the same command code the terminal runs, in this
// process, and those commands call the engine's API: one code path for the
// console, the CLI and MCP.
func runMCP(args []string, out, errw io.Writer) error {
	if len(args) > 0 && args[0] == "install" {
		return runMCPInstall(args[1:], out, errw)
	}
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(errw)
	engine := fs.String("engine", os.Getenv(brand.Env("ENGINE")), "a running engine to use (env "+brand.Env("ENGINE")+"); without it the engine runs inside this process")
	token := fs.String("token", "", "access key for --engine (env "+brand.Env("UI_TOKEN")+")")
	scope := fs.String("scope", "", "tools to offer: read, write or admin (default: admin for the engine inside this process, read for --engine)")
	otlp := fs.Bool("otlp", false, "receive OpenTelemetry on localhost (ports 4317 and 4318) from the start; otel_setup can also turn it on later")
	dataDir := fs.String("data-dir", "", "data folder for the engine inside this process (default "+brand.ConfigDir+"/data)")
	httpAddr := fs.String("http", "", "serve MCP over HTTP at ADDR/mcp instead of stdio; each request's bearer key is passed to the engine")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *scope != "" && scopeRank(*scope) == 0 {
		return usageError{"--scope must be read, write or admin"}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The protocol owns standard output. Anything else that prints
	// (warnings, the engine's start-up lines) goes to standard error, which
	// assistants keep as a log.
	protoOut := out
	if *httpAddr == "" && out == os.Stdout {
		os.Stdout = os.Stderr
		defer func() { os.Stdout = protoOut.(*os.File) }()
	}
	logw := errw

	env := &mcpEnv{scope: *scope, http: *httpAddr != ""}
	switch {
	case *engine != "":
		env.base, env.token = strings.TrimRight(*engine, "/"), firstNonEmpty(*token, os.Getenv(brand.Env("UI_TOKEN")))
		env.remote = true
		if env.scope == "" {
			env.scope = "read"
		}
	case *httpAddr != "":
		return usageError{"--http needs --engine: the team engine the requests go to"}
	default:
		sup := &embeddedEngine{dataDir: *dataDir, otlp: *otlp, log: logw}
		if err := sup.start(ctx); err != nil {
			return err
		}
		defer sup.stop()
		env.base, env.token, env.embedded = sup.base, sup.token, sup
		if env.scope == "" {
			env.scope = "admin"
		}
	}
	env.apply()
	if *httpAddr != "" || env.token != "" && env.remote {
		keyOnly.Store(true)
	}
	srv := newMCPServer(env)
	if *httpAddr != "" {
		return serveMCPHTTP(ctx, *httpAddr, srv, env, logw)
	}
	fmt.Fprintf(logw, "%s MCP server ready (engine %s, tools for %s)\n", brand.DisplayName, env.base, env.scope)
	return srv.Serve(ctx, os.Stdin, protoOut)
}

// mcpEnv is where the tools send their commands.
type mcpEnv struct {
	base, token string
	remote      bool
	http        bool // serving other computers: only what mcpOverHTTP lists
	scope       string
	embedded    *embeddedEngine
	datadog     *datadogReader
	// mu runs one command at a time: commands share process state (the
	// environment, a config warning flag), and one at a time is also what
	// a person at a terminal does.
	mu sync.Mutex
}

// apply points every command at the engine, as --engine and --token would.
func (e *mcpEnv) apply() {
	_ = os.Setenv(brand.Env("ENGINE"), e.base)
	if e.token != "" {
		_ = os.Setenv(brand.Env("UI_TOKEN"), e.token)
	}
}

// dataDir is the engine's data folder when it is on this computer.
func (e *mcpEnv) dataDir() string {
	if e.embedded != nil {
		return e.embedded.dir()
	}
	if e.remote && !isLoopback(e.base) {
		return ""
	}
	return expandHome(firstNonEmpty(os.Getenv(brand.Env("DATA_DIR")), brand.ConfigDir+"/data"))
}

func isLoopback(base string) bool {
	h := strings.TrimPrefix(strings.TrimPrefix(base, "http://"), "https://")
	if i := strings.IndexAny(h, ":/"); i >= 0 {
		h = h[:i]
	}
	return h == "127.0.0.1" || h == "localhost" || h == "::1" || h == "[::1]"
}

func scopeRank(s string) int {
	return map[string]int{"read": 1, "write": 2, "admin": 3}[s]
}

// --- the engine inside this process ---

// embeddedEngine runs the engine in this process, on a loopback port with a
// key of its own, so nothing else needs to be installed or started.
type embeddedEngine struct {
	dataDir string
	otlp    bool
	log     io.Writer
	// grpcPort and httpPort are the OpenTelemetry ports when receiving
	// (default 4317 and 4318).
	grpcPort, httpPort string

	mu          sync.Mutex
	base, token string
	port        int
	cancel      context.CancelFunc
	done        chan struct{}
}

func (s *embeddedEngine) dir() string {
	return expandHome(firstNonEmpty(s.dataDir, os.Getenv(brand.Env("DATA_DIR")), brand.ConfigDir+"/data"))
}

func newKey() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return "mcp_" + hex.EncodeToString(b)
}

func pickPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (s *embeddedEngine) start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir(), 0o700); err != nil {
		return err
	}
	if s.port == 0 {
		p, err := pickPort()
		if err != nil {
			return err
		}
		s.port, s.token = p, newKey()
	}
	s.base = fmt.Sprintf("http://127.0.0.1:%d", s.port)
	// The engine reads its console key from the environment; the commands
	// the tools run read the same variable.
	_ = os.Setenv(brand.Env("UI_TOKEN"), s.token)
	args := []string{"--ui", fmt.Sprintf("127.0.0.1:%d", s.port), "--listen", "127.0.0.1", "--data-dir", s.dir()}
	if s.otlp {
		args = append(args, "--otlp-grpc-port", firstNonEmpty(s.grpcPort, defaultGRPCPort), "--otlp-http-port", firstNonEmpty(s.httpPort, defaultHTTPPort))
	} else {
		args = append(args, "--otlp-grpc-port", "", "--otlp-http-port", "")
	}
	ectx, cancel := context.WithCancel(ctx)
	s.cancel, s.done = cancel, make(chan struct{})
	done := s.done
	go func() {
		defer close(done)
		for {
			err := runEngineCtx(ectx, args, s.log, s.log)
			if errors.Is(err, errRestart) && ectx.Err() == nil {
				fmt.Fprintln(s.log, "engine restarting (asked for in settings)")
				continue
			}
			if err != nil && ectx.Err() == nil {
				fmt.Fprintf(s.log, "engine stopped: %v\n", err)
			}
			return
		}
	}()
	return waitHealthy(ctx, s.base, s.token, done, 60*time.Second)
}

func (s *embeddedEngine) stop() {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// receiveOTLP restarts the engine with the OpenTelemetry ports open.
func (s *embeddedEngine) receiveOTLP(ctx context.Context) error {
	if s.otlp {
		return nil
	}
	s.stop()
	s.otlp = true
	return s.start(ctx)
}

// waitHealthy waits until the engine answers its health page.
func waitHealthy(ctx context.Context, base, token string, done <-chan struct{}, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	cl := &http.Client{Timeout: 2 * time.Second}
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/health", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if resp, err := cl.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return fmt.Errorf("the engine stopped while starting (see the messages above)")
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the engine did not start within %s", limit)
		}
	}
}

// --- HTTP transport, for a team ---

// serveMCPHTTP serves MCP's Streamable HTTP transport in its simplest form:
// one JSON-RPC message per POST, answered as JSON. The bearer key on each
// request is the key the commands use, so the engine decides what each
// person or script may do.
func serveMCPHTTP(ctx context.Context, addr string, srv *mcp.Server, env *mcpEnv, logw io.Writer) error {
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpHTTPHandler(srv, env))
	hs := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		_ = hs.Shutdown(sctx)
	}()
	fmt.Fprintf(logw, "%s MCP over HTTP at http://%s/mcp (engine %s)\n", brand.DisplayName, addr, env.base)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// mcpHTTPHandler answers one JSON-RPC message per POST. The engine checks
// each request's bearer key before anything else happens.
func mcpHTTPHandler(srv *mcp.Server, env *mcpEnv) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "POST JSON-RPC messages here", http.StatusMethodNotAllowed)
			return
		}
		// A web page on another site must not drive this server, even one
		// whose name was pointed at this address (DNS rebinding).
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || !strings.EqualFold(u.Host, r.Host) {
				http.Error(w, "requests from a web page on another site are refused", http.StatusForbidden)
				return
			}
		}
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || strings.TrimSpace(key) == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+brand.DisplayName+`"`)
			http.Error(w, "an access key is needed: Authorization: Bearer <key>", http.StatusUnauthorized)
			return
		}
		key = strings.TrimSpace(key)
		scope, err := env.checkKey(key)
		if errors.Is(err, errBadKey) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+brand.DisplayName+`", error="invalid_token"`)
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		if err != nil {
			http.Error(w, "the access key could not be checked: "+err.Error(), http.StatusBadGateway)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		answer := srv.HandleOne(withKey(r.Context(), key, scope), body)
		if answer == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(answer)
	})
}

type keyCtx struct{}

// checkedKey is a request's key and what the engine said it may do.
type checkedKey struct{ key, scope string }

func withKey(ctx context.Context, key, scope string) context.Context {
	return context.WithValue(ctx, keyCtx{}, checkedKey{key, scope})
}

func keyFrom(ctx context.Context) string {
	k, _ := ctx.Value(keyCtx{}).(checkedKey)
	return k.key
}

func keyScopeFrom(ctx context.Context) string {
	k, _ := ctx.Value(keyCtx{}).(checkedKey)
	return k.scope
}

// --- tomosu mcp install ---

// mcpClients are the assistants `mcp install` knows, and where each keeps
// its MCP settings.
var mcpClients = []string{"claude-code", "claude-desktop", "cursor", "vscode"}

func runMCPInstall(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("mcp install", flag.ContinueOnError)
	fs.SetOutput(errw)
	engine := fs.String("engine", "", "a team engine the assistant should use (default: the engine runs inside the MCP server)")
	token := fs.String("token", "", "access key for --engine (default: create a read key named after the assistant)")
	write := fs.Bool("write", false, "with --engine: create a key that may also scan and act on findings")
	global := fs.Bool("global", false, "claude-code, cursor: for every project, not just this folder")
	file := fs.String("file", "", "write this settings file instead of the assistant's usual one")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || !contains(mcpClients, pos[0]) {
		return usageError{fmt.Sprintf("usage: %s mcp install %s [--engine URL [--token KEY|--write]] [--global]", brand.BinaryName, strings.Join(mcpClients, "|"))}
	}
	client := pos[0]
	exe, err := os.Executable()
	if err != nil || strings.Contains(exe, string(filepath.Separator)+"go-build") {
		exe = brand.BinaryName // a test binary, or no path: rely on PATH
	}
	server := map[string]any{"command": exe, "args": []string{"mcp"}}
	if *engine != "" {
		key := *token
		if key == "" {
			scope := "read"
			if *write {
				scope = "write"
			}
			if key, err = createEngineKey(*engine, "mcp-"+client, scope); err != nil {
				return fmt.Errorf("creating a key on %s (sign in with `%s login github --engine %s`, or pass --token): %w", *engine, brand.BinaryName, *engine, err)
			}
		}
		server["args"] = []string{"mcp", "--engine", *engine}
		if *write {
			server["args"] = append(server["args"].([]string), "--scope", "write")
		}
		server["env"] = map[string]string{brand.Env("UI_TOKEN"): key}
	}
	path, shape := mcpClientFile(client, *global)
	if *file != "" {
		path = *file
	}
	if err := mergeMCPConfig(path, shape, brand.BinaryName, server); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s added to %s (%s).\n", brand.DisplayName, client, path)
	if *engine != "" {
		fmt.Fprintln(out, "The access key is in that file: keep it out of version control.")
	}
	fmt.Fprintf(out, "Restart %s, then ask it: \"What should I fix first?\"\n", client)
	return nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
