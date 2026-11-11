package main

// run: the runtime engine (CLAUDE.md §5.1): OTLP receiver, context graph,
// code linking and the local UI.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/ingest"
	"github.com/tomosuai/tomosu/engine/install"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/ui"
)

// Default listen addresses. Loopback by default (§11 single node); use
// --listen 0.0.0.0 in containers and Kubernetes.
const (
	defaultGRPCPort = "4317"
	defaultHTTPPort = "4318"
)

// warmUp is how long after start the engine reports that its windows are
// still filling.
const warmUp = 2 * time.Minute

type runtimeView struct {
	store   *graph.Store
	code    *codestore.Store
	rcv     *ingest.Receiver
	writer  *graph.Writer
	started time.Time
	window  time.Duration
}

func (v *runtimeView) annotate(s *graph.ServiceSummary) {
	version := ""
	if n := len(s.Versions); n > 0 {
		version = s.Versions[n-1]
	}
	res := v.code.Resolve(s.Name, version)
	s.Code = graph.CodeStatus{Indexed: res.Entry != nil, Match: res.Match, Reason: res.Reason}
	if res.Entry != nil {
		s.Code.Repo, s.Code.Commit = res.Entry.Repo, res.Entry.Commit
	}
}

func (v *runtimeView) Services() ([]graph.ServiceSummary, error) {
	svcs, err := v.store.Services(v.window, time.Now())
	for i := range svcs {
		v.annotate(&svcs[i])
	}
	return svcs, err
}

func (v *runtimeView) Service(id int64) (*graph.ServiceDetail, error) {
	d, err := v.store.Service(id, v.window, time.Now())
	if d != nil {
		v.annotate(&d.Summary)
	}
	return d, err
}

func (v *runtimeView) Status() ui.RuntimeStatus {
	is := v.rcv.Stats()
	cs := v.code.Summary()
	var dropped uint64
	for _, n := range is.Dropped {
		dropped += n
	}
	st := ui.RuntimeStatus{Mode: is.Mode, WarmingUp: time.Since(v.started) < warmUp, Uptime: time.Since(v.started).Round(time.Second).String(),
		Received: is.Spans + is.Logs + is.Points, Accepted: is.Accepted, Dropped: dropped, QueueFill: is.QueueFill,
		Indexes: len(cs.Indexes), IndexErrors: len(cs.Errors),
		Detail: map[string]any{"ingest": is, "writer": v.writer.Stats(), "code_indexes": cs}}
	if !is.LastReceived.IsZero() {
		st.LastReceived = time.Since(is.LastReceived).Round(time.Second).String() + " ago"
	}
	return st
}

type mapFlag map[string]string

func (m mapFlag) String() string { return fmt.Sprint(map[string]string(m)) }
func (m mapFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || k == "" || val == "" {
		return fmt.Errorf("want service=repo, got %q", v)
	}
	m[k] = val
	return nil
}

func runEngine(args []string, out, errw io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runEngineCtx(ctx, args, out, errw)
}

// runEngineCtx runs until ctx ends (a signal in normal use, cancellation in tests).
func runEngineCtx(ctx context.Context, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	listen := fs.String("listen", "127.0.0.1", "address the OTLP ports listen on (0.0.0.0 in containers)")
	grpcPort := fs.String("otlp-grpc-port", defaultGRPCPort, "OTLP/gRPC port (empty disables)")
	httpPort := fs.String("otlp-http-port", defaultHTTPPort, "OTLP/HTTP port (empty disables)")
	uiAddr := fs.String("ui", defaultUIAddr, "local UI address (empty disables)")
	indexDir := fs.String("index-dir", "", "folder of code indexes (default <data-dir>/indexes)")
	tokenFile := fs.String("ingest-token-file", "", "require collectors to send this bearer token")
	uiTokenFile := fs.String("ui-token-file", "", "fixed UI token for rule uploads (default: one-time token)")
	sample := fs.Int("sample", 20, "keep 1 in N ordinary traces in detail (errors and slow traces are always kept)")
	queue := fs.Int("queue", 2048, "ingest queue size, in batches")
	sourceLimit := fs.Float64("source-limit", 0, "max ordinary items per second per source (0 = unlimited)")
	detailTTL := fs.Duration("retain-detail", 24*time.Hour, "how long kept spans are stored")
	aggTTL := fs.Duration("retain-aggregates", 7*24*time.Hour, "how long per-minute aggregates are stored")
	window := fs.Duration("window", 15*time.Minute, "window the UI summarizes")
	maps := mapFlag{}
	fs.Var(maps, "map", "assign a service to a repository: service=repo (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dataDir := ef.dir()
	if *indexDir == "" {
		*indexDir = filepath.Join(dataDir, "indexes")
	}
	readToken := func(p string) (string, error) {
		if p == "" {
			return "", nil
		}
		b, err := os.ReadFile(p)
		return strings.TrimSpace(string(b)), err
	}
	ingestToken, err := readToken(*tokenFile)
	if err != nil {
		return err
	}
	if ingestToken == "" {
		ingestToken = os.Getenv(brand.Env("INGEST_TOKEN"))
	}

	store, err := graph.Open(filepath.Join(dataDir, "graph", "graph.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	code := codestore.Open(*indexDir, maps)
	if err := code.Reload(); err != nil {
		fmt.Fprintf(errw, "warning: code indexes: %v\n", err)
	}
	rcv := ingest.New(ingest.Config{QueueBatches: *queue, Token: ingestToken, SourceItemsPerSec: *sourceLimit})
	writer := graph.NewWriter(store, code, graph.WriterConfig{SampleOneIn: *sample})

	var wg sync.WaitGroup
	go rcv.WatchMemory(ctx, time.Second)
	stopWatch := make(chan struct{})
	go code.Watch(stopWatch, 15*time.Second)
	defer close(stopWatch)
	wctx, wcancel := context.WithCancel(context.Background())
	defer wcancel()
	wg.Add(1)
	go func() { defer wg.Done(); writer.Run(wctx, rcv, 5*time.Second) }()
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := store.Prune(time.Now(), *detailTTL, *aggTTL); err != nil {
					fmt.Fprintln(errw, "prune:", err)
				}
			}
		}
	}()

	var servers []*http.Server
	serve := func(name, addr string, h http.Handler) error {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("%s on %s: %w", name, addr, err)
		}
		srv := ingest.Server(h)
		servers = append(servers, srv)
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintf(errw, "%s: %v\n", name, err)
			}
		}()
		fmt.Fprintf(out, "%-10s %s\n", name, ln.Addr())
		return nil
	}
	fmt.Fprintf(out, "%s engine %s\n", brand.DisplayName, brand.Version)
	if *grpcPort != "" {
		if err := serve("OTLP/gRPC", net.JoinHostPort(*listen, *grpcPort), rcv.GRPCHandler()); err != nil {
			return err
		}
	}
	if *httpPort != "" {
		if err := serve("OTLP/HTTP", net.JoinHostPort(*listen, *httpPort), rcv.HTTPHandler()); err != nil {
			return err
		}
	}
	view := &runtimeView{store: store, code: code, rcv: rcv, writer: writer, started: time.Now(), window: *window}
	if *uiAddr != "" {
		cfg := ui.Config{Runtime: view}
		if kr, err := ef.keyring(); err == nil {
			if inst, err := install.New(install.Config{DataDir: dataDir, Keyring: kr,
				LicenseID: firstNonEmpty(*ef.licenseID, os.Getenv(brand.Env("LICENSE_ID")))}); err == nil {
				cfg.Installer = inst
			}
		}
		tok, err := readToken(*uiTokenFile)
		if err != nil {
			return err
		}
		oneTime := tok == ""
		if oneTime {
			tok = firstNonEmpty(os.Getenv(brand.Env("UI_TOKEN")), ui.NewToken())
		}
		cfg.Token = tok
		h, err := ui.Handler(cfg)
		if err != nil {
			return err
		}
		if err := serve("UI", *uiAddr, h); err != nil {
			return err
		}
		if cfg.Installer != nil && oneTime && os.Getenv(brand.Env("UI_TOKEN")) == "" {
			fmt.Fprintf(out, "rule upload token (valid while this process runs): %s\n", tok)
		}
	}
	cs := code.Summary()
	fmt.Fprintf(out, "data       %s\nindexes    %s (%d loaded", dataDir, *indexDir, len(cs.Indexes))
	if len(cs.Errors) > 0 {
		fmt.Fprintf(out, ", %d unreadable", len(cs.Errors))
	}
	fmt.Fprintln(out, ")")
	if ingestToken == "" && *listen != "127.0.0.1" && *listen != "localhost" {
		fmt.Fprintln(errw, "warning: OTLP ports accept data from anyone who can reach them; restrict them with a network policy or --ingest-token-file")
	}

	<-ctx.Done()
	fmt.Fprintln(out, "shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(sctx)
	}
	wcancel()
	wg.Wait() // the writer flushes what it holds before exiting
	return nil
}
