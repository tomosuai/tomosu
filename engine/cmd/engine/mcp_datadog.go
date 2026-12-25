// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/datadog"
	"github.com/tomosuai/tomosu/engine/mcp"
)

// datadogReader reads spans and logs from Datadog every minute and hands
// them to the engine's OpenTelemetry receiver, so production rules run on
// data that is already in Datadog. It reads a bounded number of items per
// poll and never retries in a loop: a slow or refusing Datadog only delays
// the next poll.
type datadogReader struct {
	client   *datadog.Client
	query    datadog.Query
	otlp     string // the engine's OTLP/HTTP address
	interval time.Duration
	perPoll  int

	mu          sync.Mutex
	spans, logs ddStream
	polls       int
	lastPoll    time.Time
	cancel      context.CancelFunc
	done        chan struct{}
}

// ddStream is how far the spans, or the logs, have been read. Each has its
// own position, so a problem with one neither repeats nor skips the other.
type ddStream struct {
	from, to time.Time // the period being read
	cursor   string    // where to continue in it; "" starts the next period
	upTo     time.Time // the newest item handed to the engine
	count    int
	err      string
}

func (d *datadogReader) start(lookback time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	d.mu.Lock()
	d.spans.from = time.Now().Add(-lookback)
	d.logs.from = d.spans.from
	d.cancel, d.done = cancel, make(chan struct{})
	d.mu.Unlock()
	go func() {
		defer close(d.done)
		for {
			d.poll(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(d.interval):
			}
		}
	}()
}

func (d *datadogReader) stop() {
	d.mu.Lock()
	cancel, done := d.cancel, d.done
	d.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// ddRead reads one page set, as Client.Spans and Client.Logs do.
type ddRead func(ctx context.Context, q datadog.Query, from, to time.Time, cursor string, max int) ([]datadog.Item, string, error)

// poll reads what arrived since the last poll. When a period holds more than
// one poll may read, the next poll continues where this one stopped, so
// nothing is skipped.
func (d *datadogReader) poll(ctx context.Context) {
	now := time.Now().Add(-30 * time.Second) // Datadog indexes with a small delay
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	d.mu.Lock()
	spans, logs := d.spans, d.logs
	d.mu.Unlock()
	d.read(pctx, &spans, now, d.client.Spans, datadog.SpansToOTLP, "/v1/traces")
	d.read(pctx, &logs, now, d.client.Logs, datadog.LogsToOTLP, "/v1/logs")
	d.mu.Lock()
	defer d.mu.Unlock()
	d.spans, d.logs = spans, logs
	d.polls++
	d.lastPoll = time.Now()
}

// read moves one stream forward. The position only moves past what the
// engine has taken.
func (d *datadogReader) read(ctx context.Context, st *ddStream, now time.Time, read ddRead, convert func([]datadog.Item) ([]byte, int), path string) {
	if st.cursor == "" {
		if !now.After(st.from) {
			return
		}
		st.to = now
	}
	st.err = ""
	items, next, err := read(ctx, d.query, st.from, st.to, st.cursor, d.perPoll)
	if len(items) > 0 {
		body, kept := convert(items)
		if kept > 0 {
			if serr := datadog.Send(ctx, nil, d.otlp, path, body); serr != nil {
				st.err = serr.Error()
				return // read the same items again next time
			}
		}
		st.count += kept
		for _, it := range items {
			if at := it.Time(); at.After(st.upTo) {
				st.upTo = at
			}
		}
	}
	switch {
	case err != nil:
		st.err = err.Error()
		if next != "" && errors.Is(err, datadog.ErrBadRequest) {
			// The cursor is no longer good: start again from the newest item read.
			next = ""
			if st.upTo.After(st.from) {
				st.from = st.upTo
			}
		}
		st.cursor = next
	case next != "":
		st.cursor = next
	default:
		st.from, st.cursor = st.to, ""
	}
}

func (d *datadogReader) status() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := fmt.Sprintf("reading %s (%s) every %s; %d spans and %d logs handed to the engine in %d polls", d.client.Site, d.query, d.interval, d.spans.count, d.logs.count, d.polls)
	if !d.lastPoll.IsZero() {
		s += fmt.Sprintf(", last at %s", d.lastPoll.Format(time.Kitchen))
	}
	for _, st := range []struct {
		name string
		ddStream
	}{{"spans", d.spans}, {"logs", d.logs}} {
		if st.cursor != "" {
			s += fmt.Sprintf(". Behind on %s: read up to %s, the rest follows in the next polls (at most %d a poll; name services or env to read less)", st.name, st.upTo.Format("Jan 2 15:04:05"), d.perPoll)
		}
		if st.err != "" {
			s += fmt.Sprintf(". Last problem with %s: %s", st.name, st.err)
		}
	}
	return s
}

// ddBase points the reader at a stand-in Datadog (tests).
var ddBase string

func runConnectDatadog(ctx context.Context, e *mcpEnv, c *mcp.Call, a targs) (*mcp.Result, error) {
	switch a.s("action") {
	case "status":
		if e.datadog == nil {
			return &mcp.Result{Text: "Not reading from Datadog. Connect with action connect and a read-only API key and application key."}, nil
		}
		return &mcp.Result{Text: e.datadog.status()}, nil
	case "disconnect":
		if e.datadog == nil {
			return &mcp.Result{Text: "Not reading from Datadog."}, nil
		}
		e.datadog.stop()
		e.datadog = nil
		return &mcp.Result{Text: "Stopped reading from Datadog. What was read stays in the engine until it ages out."}, nil
	}
	api := firstNonEmpty(a.s("api_key"), os.Getenv("DD_API_KEY"))
	app := firstNonEmpty(a.s("app_key"), os.Getenv("DD_APP_KEY"), os.Getenv("DD_APPLICATION_KEY"))
	if api == "" || app == "" {
		return nil, fmt.Errorf("connect needs a Datadog API key and application key: pass api_key and app_key, or set DD_API_KEY and DD_APP_KEY where the MCP server starts (keeps them out of the conversation)")
	}
	otlp, err := e.otlpAddress(ctx)
	if err != nil {
		return nil, err
	}
	lookback := time.Duration(a.n("lookback_minutes")) * time.Minute
	if lookback <= 0 {
		lookback = time.Hour
	}
	if lookback > 24*time.Hour {
		lookback = 24 * time.Hour
	}
	r := &datadogReader{
		client:   &datadog.Client{Site: firstNonEmpty(a.s("site"), os.Getenv("DD_SITE"), "datadoghq.com"), APIKey: api, AppKey: app, BaseURL: ddBase},
		query:    datadog.Query{Services: a.list("services"), Env: a.s("env")},
		otlp:     otlp,
		interval: time.Minute,
		perPoll:  5000,
	}
	// Check the keys before keeping them: one small read.
	now := time.Now()
	if _, _, err := r.client.Spans(ctx, r.query, now.Add(-5*time.Minute), now, "", 1); err != nil {
		return nil, err
	}
	if e.datadog != nil {
		e.datadog.stop()
	}
	e.datadog = r
	r.start(lookback)
	return &mcp.Result{Text: fmt.Sprintf("Reading from Datadog (%s, %s): the last %s now, then every minute while this MCP server runs. "+
		"Production findings appear within a few minutes: check with otel_verify, then findings with view runtime. "+
		"For the link to code, connect the code too (connect_code or connect_code_host); Datadog's version tag should be the deployed git commit.",
		r.client.Site, r.query, lookback)}, nil
}

// otlpAddress is where OpenTelemetry for the engine goes: the engine
// inside this server (opening its receiver when needed), or the engine's
// host on port 4318.
func (e *mcpEnv) otlpAddress(ctx context.Context) (string, error) {
	if e.embedded != nil {
		if err := e.embedded.receiveOTLP(ctx); err != nil {
			return "", err
		}
		e.base, e.token = e.embedded.base, e.embedded.token
		e.apply()
		return "http://127.0.0.1:" + firstNonEmpty(e.embedded.httpPort, defaultHTTPPort), nil
	}
	h := strings.TrimPrefix(strings.TrimPrefix(e.base, "http://"), "https://")
	if i := strings.IndexAny(h, ":/"); i >= 0 {
		h = h[:i]
	}
	return "http://" + h + ":" + defaultHTTPPort, nil
}
