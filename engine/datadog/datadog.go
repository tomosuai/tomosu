// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package datadog reads recent spans and logs from Datadog's search APIs,
// with a read-only API key and application key, and turns them into
// OpenTelemetry (OTLP/JSON), so the engine's production rules run on data
// that is already in Datadog. Nothing is sent anywhere but the engine the
// caller names.
package datadog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Client reads from one Datadog site.
type Client struct {
	// Site is the Datadog site, such as datadoghq.com or datadoghq.eu.
	Site           string
	APIKey, AppKey string
	HTTP           *http.Client
	// BaseURL overrides https://api.<Site> (tests).
	BaseURL string
}

func (c *Client) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	site := strings.TrimPrefix(strings.TrimPrefix(c.Site, "https://"), "api.")
	if site == "" {
		site = "datadoghq.com"
	}
	return "https://api." + strings.TrimRight(site, "/")
}

func (c *Client) post(ctx context.Context, path string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("DD-API-KEY", c.APIKey)
	req.Header.Set("DD-APPLICATION-KEY", c.AppKey)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("Datadog refused the keys (%s): the application key needs the apm_read and logs_read_data scopes", resp.Status)
	case resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("Datadog's rate limit was reached (%s); reading resumes at the next poll", resp.Status)
	case resp.StatusCode == http.StatusBadRequest:
		return fmt.Errorf("%w (%s): %s", ErrBadRequest, resp.Status, strings.TrimSpace(string(data[:min(len(data), 300)])))
	case resp.StatusCode/100 != 2:
		return fmt.Errorf("Datadog answered %s: %s", resp.Status, strings.TrimSpace(string(data[:min(len(data), 300)])))
	}
	return json.Unmarshal(data, out)
}

// ErrBadRequest is Datadog refusing the request itself, such as a cursor
// that is no longer valid.
var ErrBadRequest = errors.New("Datadog did not accept the request")

// Query narrows what is read.
type Query struct {
	Services []string
	Env      string
}

func (q Query) String() string {
	var parts []string
	if len(q.Services) == 1 {
		parts = append(parts, "service:"+q.Services[0])
	} else if len(q.Services) > 1 {
		var ss []string
		for _, s := range q.Services {
			ss = append(ss, "service:"+s)
		}
		parts = append(parts, "("+strings.Join(ss, " OR ")+")")
	}
	if q.Env != "" {
		parts = append(parts, "env:"+q.Env)
	}
	if len(parts) == 0 {
		return "*"
	}
	return strings.Join(parts, " ")
}

// Item is one span or log as Datadog returns it.
type Item struct {
	ID         string         `json:"id"`
	Attributes map[string]any `json:"attributes"`
}

type page struct {
	Data []Item `json:"data"`
	Meta struct {
		Page struct {
			After string `json:"after"`
		} `json:"page"`
	} `json:"meta"`
}

// Spans reads spans between from and to, oldest first, up to max. cursor
// continues an earlier read of the same period ("" starts it). next is where
// to continue, "" once everything was read. With an error, the items read
// before it are returned and next is the page that failed.
func (c *Client) Spans(ctx context.Context, q Query, from, to time.Time, cursor string, max int) (items []Item, next string, err error) {
	return c.search(ctx, "/api/v2/spans/events/search", true, q, from, to, cursor, max)
}

// Logs reads logs as Spans reads spans.
func (c *Client) Logs(ctx context.Context, q Query, from, to time.Time, cursor string, max int) (items []Item, next string, err error) {
	return c.search(ctx, "/api/v2/logs/events/search", false, q, from, to, cursor, max)
}

func (c *Client) search(ctx context.Context, path string, wrapped bool, q Query, from, to time.Time, cursor string, max int) ([]Item, string, error) {
	var all []Item
	for len(all) < max {
		limit := min(1000, max-len(all))
		pg := map[string]any{"limit": limit}
		if cursor != "" {
			pg["cursor"] = cursor
		}
		attrs := map[string]any{
			"filter": map[string]any{"from": from.UTC().Format(time.RFC3339), "to": to.UTC().Format(time.RFC3339), "query": q.String()},
			"page":   pg,
			"sort":   "timestamp",
		}
		var body any = attrs
		if wrapped {
			body = map[string]any{"data": map[string]any{"type": "search_request", "attributes": attrs}}
		}
		var p page
		if err := c.post(ctx, path, body, &p); err != nil {
			return all, cursor, err
		}
		all = append(all, p.Data...)
		if p.Meta.Page.After == "" || len(p.Data) == 0 {
			return all, "", nil
		}
		cursor = p.Meta.Page.After
	}
	return all, cursor, nil
}

// Time is when a span started or a log was written, zero when unknown.
func (it Item) Time() time.Time {
	for _, k := range []string{"start_timestamp", "timestamp"} {
		if n, err := strconv.ParseInt(nanos(getS(it.Attributes, k)), 10, 64); err == nil {
			return time.Unix(0, n)
		}
	}
	return time.Time{}
}

// --- conversion to OTLP/JSON ---

type kv = map[string]any

func str(v string) kv        { return kv{"stringValue": v} }
func num(v int64) kv         { return kv{"intValue": strconv.FormatInt(v, 10)} }
func attr(k string, v kv) kv { return kv{"key": k, "value": v} }

// get reads a nested value: get(m, "http", "status_code").
func get(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

func getS(m map[string]any, path ...string) string {
	switch v := get(m, path...).(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	}
	return ""
}

// first returns the first non-empty value among several places.
func first(m map[string]any, paths ...[]string) string {
	for _, p := range paths {
		if s := getS(m, p...); s != "" {
			return s
		}
	}
	return ""
}

func tag(tags any, key string) string {
	xs, _ := tags.([]any)
	for _, x := range xs {
		if s, ok := x.(string); ok {
			if v, ok := strings.CutPrefix(s, key+":"); ok {
				return v
			}
		}
	}
	return ""
}

func nanos(s string) string {
	if s == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return strconv.FormatInt(t.UnixNano(), 10)
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil { // epoch ms or ns
		if n < 1e15 {
			n *= int64(time.Millisecond)
		}
		return strconv.FormatInt(n, 10)
	}
	return ""
}

// hexID turns a Datadog id (decimal, or already hex) into OTLP hex of the
// given byte length; "" and "0" give "".
func hexID(id string, bytesLen int) string {
	id = strings.TrimSpace(id)
	if id == "" || id == "0" {
		return ""
	}
	n, ok := new(big.Int).SetString(id, 10)
	if !ok {
		if _, ok := new(big.Int).SetString(id, 16); !ok {
			return ""
		}
		h := strings.ToLower(id)
		if len(h) > bytesLen*2 {
			return h[len(h)-bytesLen*2:]
		}
		return strings.Repeat("0", bytesLen*2-len(h)) + h
	}
	h := n.Text(16)
	if len(h) > bytesLen*2 {
		return h[len(h)-bytesLen*2:]
	}
	return strings.Repeat("0", bytesLen*2-len(h)) + h
}

type resKey struct{ service, version, env, host string }

func resource(k resKey) kv {
	attrs := []kv{attr("service.name", str(k.service))}
	if k.version != "" {
		attrs = append(attrs, attr("service.version", str(k.version)))
	}
	if k.env != "" {
		attrs = append(attrs, attr("deployment.environment.name", str(k.env)))
	}
	if k.host != "" {
		attrs = append(attrs, attr("host.name", str(k.host)))
	}
	attrs = append(attrs, attr("telemetry.source", str("datadog")))
	return kv{"attributes": attrs}
}

func keyOf(a map[string]any) resKey {
	tags := a["tags"]
	return resKey{
		service: first(a, []string{"service"}, []string{"attributes", "service"}),
		version: firstNonEmpty(first(a, []string{"version"}, []string{"attributes", "version"}, []string{"custom", "version"}), tag(tags, "version")),
		env:     firstNonEmpty(first(a, []string{"env"}, []string{"attributes", "env"}), tag(tags, "env")),
		host:    first(a, []string{"host"}, []string{"attributes", "host"}),
	}
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// custom is where Datadog keeps a span's own attributes ("custom" in the
// search API; some answers use "attributes").
func custom(a map[string]any) map[string]any {
	if m, ok := a["custom"].(map[string]any); ok {
		return m
	}
	if m, ok := a["attributes"].(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func sortedKeys(m map[resKey][]kv) []resKey {
	ks := make([]resKey, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Slice(ks, func(i, j int) bool { return fmt.Sprint(ks[i]) < fmt.Sprint(ks[j]) })
	return ks
}

// SpansToOTLP turns Datadog spans into an OTLP/JSON traces request.
// Spans with no service, id or time are left out; the count says how many
// were kept.
func SpansToOTLP(items []Item) ([]byte, int) {
	byRes := map[resKey][]kv{}
	kept := 0
	for _, it := range items {
		a := it.Attributes
		k := keyOf(a)
		c := custom(a)
		traceID := hexID(first(a, []string{"trace_id"}), 16)
		spanID := hexID(first(a, []string{"span_id"}), 8)
		start, end := nanos(getS(a, "start_timestamp")), nanos(getS(a, "end_timestamp"))
		if k.service == "" || traceID == "" || spanID == "" || start == "" {
			continue
		}
		if end == "" {
			end = start
		}
		typ := strings.ToLower(first(a, []string{"type"}))
		name := firstNonEmpty(first(a, []string{"resource_name"}), getS(c, "operation_name"), first(a, []string{"operation_name"}), "span")
		var attrs []kv
		add := func(k, v string) {
			if v != "" {
				attrs = append(attrs, attr(k, str(v)))
			}
		}
		add("http.request.method", first(c, []string{"http", "method"}))
		if sc := first(c, []string{"http", "status_code"}); sc != "" {
			if n, err := strconv.ParseInt(sc, 10, 64); err == nil {
				attrs = append(attrs, attr("http.response.status_code", num(n)))
			}
		}
		route := first(c, []string{"http", "route"}, []string{"http", "url_details", "path"})
		add("url.full", first(c, []string{"http", "url"}))
		dbSystem := first(c, []string{"db", "system"}, []string{"db", "type"})
		switch typ {
		case "redis", "memcached":
			dbSystem = firstNonEmpty(dbSystem, typ)
		case "cache":
			dbSystem = firstNonEmpty(dbSystem, "redis")
		}
		add("db.system", dbSystem)
		if dbSystem != "" {
			add("db.namespace", first(c, []string{"db", "instance"}, []string{"db", "name"}))
			add("db.statement", first(c, []string{"db", "statement"}))
		}
		add("server.address", first(c, []string{"out", "host"}, []string{"peer", "hostname"}, []string{"network", "destination", "name"}))
		add("peer.service", first(c, []string{"peer", "service"}))
		add("code.function", first(c, []string{"code", "function"}))
		add("code.filepath", first(c, []string{"code", "filepath"}))
		add("messaging.system", first(c, []string{"messaging", "system"}))

		kind := 1 // internal
		switch strings.ToLower(firstNonEmpty(first(c, []string{"span", "kind"}), first(a, []string{"span_kind"}))) {
		case "server":
			kind = 2
		case "client":
			kind = 3
		case "producer":
			kind = 4
		case "consumer":
			kind = 5
		default:
			switch typ {
			case "web":
				kind = 2
			case "http", "grpc", "db", "sql", "cache", "redis", "memcached", "cassandra", "mongodb", "elasticsearch", "graphql":
				kind = 3
			case "queue", "worker":
				kind = 5
			}
		}
		if kind == 2 && route != "" {
			add("http.route", route)
		} else if route != "" {
			add("url.path", route)
		}
		span := kv{"traceId": traceID, "spanId": spanID, "name": name, "kind": kind,
			"startTimeUnixNano": start, "endTimeUnixNano": end, "attributes": attrs}
		if pid := hexID(first(a, []string{"parent_id"}), 8); pid != "" {
			span["parentSpanId"] = pid
		}
		errType := first(c, []string{"error", "type"}, []string{"error", "kind"})
		errMsg := first(c, []string{"error", "message"}, []string{"error", "msg"})
		isErr := errType != "" || errMsg != "" || strings.EqualFold(first(a, []string{"status"}), "error") || getS(a, "error") == "1"
		if sc := first(c, []string{"http", "status_code"}); kind == 2 && strings.HasPrefix(sc, "5") {
			isErr = true
		}
		if isErr {
			span["status"] = kv{"code": 2, "message": errMsg}
			if errType != "" || errMsg != "" {
				ev := []kv{}
				if errType != "" {
					ev = append(ev, attr("exception.type", str(errType)))
				}
				if errMsg != "" {
					ev = append(ev, attr("exception.message", str(errMsg)))
				}
				if st := first(c, []string{"error", "stack"}); st != "" {
					ev = append(ev, attr("exception.stacktrace", str(st)))
				}
				span["events"] = []kv{{"name": "exception", "timeUnixNano": end, "attributes": ev}}
			}
		}
		byRes[k] = append(byRes[k], span)
		kept++
	}
	var rs []kv
	for _, k := range sortedKeys(byRes) {
		rs = append(rs, kv{"resource": resource(k), "scopeSpans": []kv{{"scope": kv{"name": "datadog-import"}, "spans": byRes[k]}}})
	}
	b, _ := json.Marshal(kv{"resourceSpans": rs})
	return b, kept
}

// LogsToOTLP turns Datadog logs into an OTLP/JSON logs request.
func LogsToOTLP(items []Item) ([]byte, int) {
	byRes := map[resKey][]kv{}
	kept := 0
	for _, it := range items {
		a := it.Attributes
		k := keyOf(a)
		ts := nanos(getS(a, "timestamp"))
		if k.service == "" || ts == "" {
			continue
		}
		inner, _ := a["attributes"].(map[string]any)
		if inner == nil {
			inner = map[string]any{}
		}
		status := strings.ToLower(firstNonEmpty(getS(a, "status"), getS(inner, "status"), getS(inner, "level")))
		sev := map[string]int{"trace": 1, "debug": 5, "info": 9, "notice": 10, "ok": 9, "warn": 13, "warning": 13,
			"error": 17, "err": 17, "critical": 21, "crit": 21, "alert": 22, "emergency": 23, "emerg": 23, "fatal": 21}[status]
		rec := kv{"timeUnixNano": ts, "observedTimeUnixNano": ts, "body": str(firstNonEmpty(getS(a, "message"), getS(inner, "message")))}
		if sev > 0 {
			rec["severityNumber"] = sev
			rec["severityText"] = strings.ToUpper(status)
		}
		if t := hexID(first(inner, []string{"dd", "trace_id"}, []string{"trace_id"}), 16); t != "" {
			rec["traceId"] = t
		}
		if s := hexID(first(inner, []string{"dd", "span_id"}, []string{"span_id"}), 8); s != "" {
			rec["spanId"] = s
		}
		var attrs []kv
		add := func(k, v string) {
			if v != "" {
				attrs = append(attrs, attr(k, str(v)))
			}
		}
		add("exception.type", first(inner, []string{"error", "kind"}, []string{"error", "type"}))
		add("exception.message", first(inner, []string{"error", "message"}))
		add("exception.stacktrace", first(inner, []string{"error", "stack"}))
		add("code.filepath", first(inner, []string{"logger", "file"}))
		add("code.function", first(inner, []string{"logger", "method_name"}))
		if len(attrs) > 0 {
			rec["attributes"] = attrs
		}
		byRes[k] = append(byRes[k], rec)
		kept++
	}
	var rl []kv
	for _, k := range sortedKeys(byRes) {
		rl = append(rl, kv{"resource": resource(k), "scopeLogs": []kv{{"scope": kv{"name": "datadog-import"}, "logRecords": byRes[k]}}})
	}
	b, _ := json.Marshal(kv{"resourceLogs": rl})
	return b, kept
}

// Send posts an OTLP/JSON request to an engine's OTLP/HTTP receiver
// (base like http://127.0.0.1:4318; path /v1/traces or /v1/logs).
func Send(ctx context.Context, hc *http.Client, base, path string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the engine's OpenTelemetry receiver answered %s", resp.Status)
	}
	return nil
}
