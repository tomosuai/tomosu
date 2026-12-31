// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tomosuai/tomosu/engine/appcontract"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
)

// The event sink. With Config.EventsURL set, the service tells that address
// what it did: installations, repositories, setup pull requests, commands
// and tokens (appcontract.Events). An event says what happened and where
// (installation, account, repository, pull request), never who: no
// sender's or commenter's login, no comment text, no token, no address.
//
// Sending never holds up a webhook or a token request: events wait in a
// bounded buffer (dropped and counted when it is full) and a background
// sender posts them in batches. A sink that is down or refuses them loses
// those events and nothing else.

// eventsTuning are the sink's limits; tests shorten them.
type eventsTuning struct {
	buffer   int           // events waiting to be sent
	batch    int           // events per request
	interval time.Duration // a part batch is sent after this long
	attempts int           // tries per batch, on a network error, 429 or 5xx
	backoff  time.Duration // before the second try; doubled for each later one
	timeout  time.Duration // one request
	grace    time.Duration // how long a stopping service keeps sending
	logEvery time.Duration // at most one log line about trouble this often
}

func defaultEventsTuning() eventsTuning {
	return eventsTuning{buffer: 10_000, batch: 100, interval: 5 * time.Second, attempts: 3,
		backoff: time.Second, timeout: 10 * time.Second, grace: 5 * time.Second, logEvery: time.Minute}
}

type eventAccount struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

type eventRepository struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
}

// eventDetail holds the only keys a detail may carry
// (appcontract.DetailKeys), each left out when empty.
type eventDetail struct {
	Step      string `json:"step,omitempty"`
	EventName string `json:"event_name,omitempty"`
	Command   string `json:"command,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Count     *int   `json:"count,omitempty"`
}

// event is one event as the sink receives it. Every key is always present;
// those that do not apply are null.
type sinkEvent struct {
	Event          string           `json:"event"`
	At             string           `json:"at"`
	InstallationID *int64           `json:"installation_id"`
	Account        *eventAccount    `json:"account"`
	Repository     *eventRepository `json:"repository"`
	PR             *int             `json:"pr"`
	Detail         eventDetail      `json:"detail"`
}

func newEvent(name string) sinkEvent { return sinkEvent{Event: name} }

func (e sinkEvent) withInstallationID(id int64) sinkEvent {
	if id > 0 {
		e.InstallationID = &id
	}
	return e
}

// withAccount sets the account the app is installed on: an organization or
// a personal account. Any other kind is left out.
func (e sinkEvent) withAccount(id int64, login, typ string) sinkEvent {
	if id > 0 && (typ == "Organization" || typ == "User") && appcontract.Login.MatchString(login) {
		e.Account = &eventAccount{ID: id, Login: login, Type: typ}
	}
	return e
}

// withInstallation sets the installation and its account.
func (e sinkEvent) withInstallation(in Installation) sinkEvent {
	return e.withInstallationID(in.ID).withAccount(in.AccountID, in.Login, in.AccountType)
}

func (e sinkEvent) withRepo(id int64, fullName string) sinkEvent {
	if id > 0 && fullNamePattern.MatchString(fullName) && !strings.Contains(fullName, "..") {
		e.Repository = &eventRepository{ID: id, FullName: fullName}
	}
	return e
}

func (e sinkEvent) withPR(n int) sinkEvent {
	if n > 0 {
		e.PR = &n
	}
	return e
}

func (e sinkEvent) withDetail(d eventDetail) sinkEvent { e.Detail = d; return e }

func (e sinkEvent) withCount(n int) sinkEvent { e.Detail.Count = &n; return e }

// clean drops any detail value that is not one the sink accepts, so a
// malformed value from a payload never costs the whole batch.
func (d eventDetail) clean() eventDetail {
	if d.Step != appcontract.StepScan && d.Step != appcontract.StepFix {
		d.Step = ""
	}
	if !appcontract.ReasonCode.MatchString(d.EventName) {
		d.EventName = ""
	}
	if !appcontract.KnownCommand(d.Command) {
		d.Command = ""
	}
	if !appcontract.ReasonCode.MatchString(d.Reason) {
		d.Reason = ""
	}
	if d.Count != nil && *d.Count < 0 {
		d.Count = nil
	}
	return d
}

// emit hands e to the sink, if there is one. It never blocks.
func (s *Server) emit(e sinkEvent) {
	if s.events == nil {
		return
	}
	e.At = s.now().UTC().Format(time.RFC3339)
	e.Detail = e.Detail.clean()
	s.events.add(e)
}

// validEventsURL checks the sink's address: https, or http to this machine
// only; no user name or password in it (the token goes in a header).
func validEventsURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("events URL %q is not an absolute http(s) address", raw)
	}
	if u.User != nil {
		return errors.New("the events URL must not carry a user name or password: put the token in the events token file")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !loopbackHost(u.Hostname()) {
			return fmt.Errorf("events URL %q: http is allowed only to this machine (localhost, 127.0.0.1, ::1); use https", raw)
		}
	default:
		return fmt.Errorf("events URL %q is not an http(s) address", raw)
	}
	return nil
}

func loopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// validEventsToken checks the bearer token: present, and one header-safe
// word.
func validEventsToken(tok string) error {
	if tok == "" {
		return errors.New("an events URL needs a token (the events token file): the sink must know the events are from this service")
	}
	for _, r := range tok {
		if r <= ' ' || r == 0x7f {
			return errors.New("the events token holds a space or a control character")
		}
	}
	return nil
}

// eventSink posts events to one address in batches, from one goroutine.
type eventSink struct {
	url, token string
	hc         *http.Client
	logf       func(string, ...any)
	tune       eventsTuning

	ch      chan sinkEvent
	closed  atomic.Bool
	dropped atomic.Int64 // the buffer was full, or the service was stopping
	failed  atomic.Int64 // in batches the sink did not take
	sent    atomic.Int64

	ctx    context.Context
	cancel context.CancelFunc
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once

	// Only the sender goroutine touches these.
	lastLog      time.Time
	toldDropped  int64
	pendingTrbl  string
	pendingTrblN int
}

func newEventSink(rawURL, token string, base *http.Client, logf func(string, ...any), tune eventsTuning) *eventSink {
	hc := &http.Client{Timeout: tune.timeout}
	if base != nil {
		hc.Transport = base.Transport
	}
	ctx, cancel := context.WithCancel(context.Background())
	k := &eventSink{url: rawURL, token: token, hc: safehttp.Guard(hc), logf: logf, tune: tune,
		ch: make(chan sinkEvent, tune.buffer), ctx: ctx, cancel: cancel, stop: make(chan struct{}), done: make(chan struct{})}
	go k.run()
	return k
}

// add queues e without waiting; when the buffer is full, or the sink is
// stopping, e is dropped and counted.
func (k *eventSink) add(e sinkEvent) {
	if k.closed.Load() {
		k.dropped.Add(1)
		return
	}
	select {
	case k.ch <- e:
	default:
		k.dropped.Add(1)
	}
}

func (k *eventSink) run() {
	defer close(k.done)
	tick := time.NewTicker(k.tune.interval)
	defer tick.Stop()
	batch := make([]sinkEvent, 0, k.tune.batch)
	flush := func() {
		if len(batch) > 0 {
			k.send(batch)
			batch = batch[:0]
		}
		k.reportDrops(false)
	}
	for {
		select {
		case e := <-k.ch:
			batch = append(batch, e)
			if len(batch) >= k.tune.batch {
				flush()
			}
		case <-tick.C:
			flush()
		case <-k.stop:
			for {
				select {
				case e := <-k.ch:
					batch = append(batch, e)
					if len(batch) >= k.tune.batch {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

// send posts one batch, trying again after a network error, a 429 or a 5xx.
// Any other answer but 2xx drops the batch.
func (k *eventSink) send(batch []sinkEvent) {
	body, err := json.Marshal(struct {
		Events []sinkEvent `json:"events"`
	}{batch})
	if err != nil {
		k.trouble(len(batch), "could not encode events: "+err.Error())
		return
	}
	wait := k.tune.backoff
	for attempt := 1; ; attempt++ {
		status, err := k.post(body)
		var why string
		switch {
		case err != nil:
			why = "the sink could not be reached: " + err.Error()
		case status >= 200 && status < 300:
			k.sent.Add(int64(len(batch)))
			return
		case status == http.StatusTooManyRequests || status >= 500:
			why = fmt.Sprintf("the sink answered %d", status)
		default:
			k.trouble(len(batch), fmt.Sprintf("the sink refused them (%d)", status))
			return
		}
		if attempt >= k.tune.attempts || k.ctx.Err() != nil {
			k.trouble(len(batch), fmt.Sprintf("%s, %d tries", why, attempt))
			return
		}
		select {
		case <-time.After(wait):
		case <-k.ctx.Done():
		}
		wait *= 2
	}
}

func (k *eventSink) post(body []byte) (int, error) {
	req, err := http.NewRequestWithContext(k.ctx, http.MethodPost, k.url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+k.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := k.hc.Do(req)
	if err != nil {
		// The cause only: never the request, its address or its headers.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
	return res.StatusCode, nil
}

// trouble counts n events the sink did not take and logs why, at most once
// per logEvery.
func (k *eventSink) trouble(n int, why string) {
	k.failed.Add(int64(n))
	k.pendingTrbl, k.pendingTrblN = why, k.pendingTrblN+n
	if time.Since(k.lastLog) < k.tune.logEvery {
		return
	}
	k.lastLog = time.Now()
	k.logf("events: %d dropped: %s (%d dropped in all)", k.pendingTrblN, k.pendingTrbl, k.failed.Load())
	k.pendingTrbl, k.pendingTrblN = "", 0
}

// reportDrops logs events dropped because the buffer was full, at most once
// per logEvery (or now, when the sink stops).
func (k *eventSink) reportDrops(final bool) {
	d := k.dropped.Load()
	if d == k.toldDropped || (!final && time.Since(k.lastLog) < k.tune.logEvery) {
		return
	}
	k.lastLog = time.Now()
	k.logf("events: %d dropped because the buffer (%d) was full or the service was stopping", d-k.toldDropped, k.tune.buffer)
	k.toldDropped = d
}

// close sends what is buffered, for up to grace, then gives up on the rest.
func (k *eventSink) close() {
	k.once.Do(func() {
		k.closed.Store(true)
		close(k.stop)
		select {
		case <-k.done:
		case <-time.After(k.tune.grace):
			k.cancel()
			<-k.done
		}
		k.cancel()
		k.reportDrops(true)
		if k.pendingTrblN > 0 {
			k.logf("events: %d dropped: %s (%d dropped in all)", k.pendingTrblN, k.pendingTrbl, k.failed.Load())
		}
	})
}
