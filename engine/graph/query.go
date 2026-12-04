// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/link"
)

// CodeStatus says whether and how a service's code is indexed.
type CodeStatus struct {
	Indexed bool   `json:"indexed"`
	Repo    string `json:"repo,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Match   string `json:"match,omitempty"`
	Reason  string `json:"reason"`
	// ThirdParty names the software the service was recognised as (such as
	// "LiteLLM Proxy") when it has no index and none is expected.
	ThirdParty string `json:"third_party,omitempty"`
}

// ServiceSummary is one row of the services list.
type ServiceSummary struct {
	ID              int64     `json:"id"`
	Env             string    `json:"env"`
	Cluster         string    `json:"cluster"`
	Namespace       string    `json:"namespace,omitempty"`
	Name            string    `json:"name"`
	FirstSeen       time.Time `json:"first_seen"`
	LastSeen        time.Time `json:"last_seen"`
	Instances       int       `json:"instances"`
	Versions        []string  `json:"versions"`
	Requests        int64     `json:"requests"`
	Errors          int64     `json:"errors"`
	ErrorRate       float64   `json:"error_rate"`
	P95Ms           float64   `json:"p95_ms"`
	Endpoints       int       `json:"endpoints"`
	LinkedEndpoints int       `json:"linked_endpoints"`
	LogTemplates    int       `json:"log_templates"`
	LogsWithTrace   float64   `json:"logs_with_trace_ids"`
	// Log lines by level (OpenTelemetry severity number: below 13 info, 13-16
	// warn, 17 and above error and fatal).
	LogInfo  int64      `json:"log_info,omitempty"`
	LogWarn  int64      `json:"log_warn,omitempty"`
	LogError int64      `json:"log_error,omitempty"`
	Code     CodeStatus `json:"code"`
	Warnings []string   `json:"warnings,omitempty"`
}

// OpView is an endpoint, dependency or internal operation over a window.
type OpView struct {
	ID        int64            `json:"id"`
	Kind      string           `json:"kind"`
	System    string           `json:"system,omitempty"`
	Name      string           `json:"name"`
	Peer      string           `json:"peer,omitempty"`
	Count     int64            `json:"count"`
	Errors    int64            `json:"errors"`
	ErrorRate float64          `json:"error_rate"`
	AvgMs     float64          `json:"avg_ms"`
	P50Ms     float64          `json:"p50_ms"`
	P95Ms     float64          `json:"p95_ms"`
	P99Ms     float64          `json:"p99_ms"`
	MaxMs     float64          `json:"max_ms"`
	Codes     map[string]int64 `json:"codes,omitempty"`
	Link      *link.Link       `json:"link,omitempty"`
}

// ExceptionView is an exception type seen on an operation.
type ExceptionView struct {
	Operation string     `json:"operation"`
	Type      string     `json:"type"`
	Message   string     `json:"message"`
	Count     int64      `json:"count"`
	LastSeen  time.Time  `json:"last_seen"`
	Link      *link.Link `json:"link,omitempty"`
}

// LogView is a log template.
type LogView struct {
	ID        int64      `json:"id"`
	Severity  int        `json:"severity"`
	Template  string     `json:"template"`
	Count     int64      `json:"count"`
	WithTrace int64      `json:"with_trace_id"`
	LastSeen  time.Time  `json:"last_seen"`
	Link      *link.Link `json:"link,omitempty"`
}

// InstanceView is one instance at one version.
type InstanceView struct {
	Instance string    `json:"instance"`
	Version  string    `json:"version"`
	Language string    `json:"language,omitempty"`
	LastSeen time.Time `json:"last_seen"`
}

// MetricView summarizes a metric over the window.
type MetricView struct {
	Name string  `json:"name"`
	Unit string  `json:"unit,omitempty"`
	Kind string  `json:"kind"`
	Last float64 `json:"last"`
	Max  float64 `json:"max"`
}

// ServiceDetail is one service.
type ServiceDetail struct {
	Summary      ServiceSummary  `json:"summary"`
	Endpoints    []OpView        `json:"endpoints"`
	Dependencies []OpView        `json:"dependencies"`
	Internal     []OpView        `json:"internal"`
	Exceptions   []ExceptionView `json:"exceptions"`
	Logs         []LogView       `json:"logs"`
	Instances    []InstanceView  `json:"instances"`
	Metrics      []MetricView    `json:"metrics"`
}

func ms(t int64) time.Time {
	if t == 0 {
		return time.Time{}
	}
	return time.UnixMilli(t).UTC()
}

// percentile from merged histogram buckets (upper bound of the bucket that
// holds the percentile; capped at the observed max).
func percentile(b []int64, total int64, p, max float64) float64 {
	if total == 0 {
		return 0
	}
	target := int64(math.Ceil(p * float64(total)))
	var c int64
	for i, n := range b {
		c += n
		if c >= target {
			ub := Buckets[i]
			if math.IsInf(ub, 1) || ub > max {
				return max
			}
			return ub
		}
	}
	return max
}

// opStats aggregates operations of a service since a minute.
func (s *Store) opStats(svc int64, since int64) (map[int64]*OpView, error) {
	rows, err := s.db.Query(`SELECT o.id, o.kind, o.system, o.name, o.peer, m.count, m.errors, m.sum_ms, m.max_ms, m.buckets, m.codes
		FROM operations o JOIN op_minutes m ON m.op_id = o.id WHERE o.service_id = ? AND m.minute >= ?`, svc, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*OpView{}
	sums := map[int64]float64{}
	buckets := map[int64][]int64{}
	for rows.Next() {
		var id, count, errs int64
		var kind, system, name, peer, bs, cs string
		var sum, mx float64
		if err := rows.Scan(&id, &kind, &system, &name, &peer, &count, &errs, &sum, &mx, &bs, &cs); err != nil {
			return nil, err
		}
		o := out[id]
		if o == nil {
			o = &OpView{ID: id, Kind: kind, System: system, Name: name, Peer: peer, Codes: map[string]int64{}}
			out[id] = o
			buckets[id] = make([]int64, len(Buckets))
		}
		o.Count += count
		o.Errors += errs
		o.MaxMs = math.Max(o.MaxMs, mx)
		sums[id] += sum
		var b []int64
		var c map[string]int64
		json.Unmarshal([]byte(bs), &b)
		json.Unmarshal([]byte(cs), &c)
		for i := range b {
			if i < len(buckets[id]) {
				buckets[id][i] += b[i]
			}
		}
		for k, n := range c {
			o.Codes[k] += n
		}
	}
	for id, o := range out {
		if o.Count > 0 {
			o.AvgMs = round(sums[id] / float64(o.Count))
			o.ErrorRate = round(float64(o.Errors) / float64(o.Count))
		}
		o.P50Ms = percentile(buckets[id], o.Count, 0.5, o.MaxMs)
		o.P95Ms = percentile(buckets[id], o.Count, 0.95, o.MaxMs)
		o.P99Ms = percentile(buckets[id], o.Count, 0.99, o.MaxMs)
		o.MaxMs = round(o.MaxMs)
		if len(o.Codes) == 0 {
			o.Codes = nil
		}
	}
	return out, rows.Err()
}

func round(f float64) float64 { return math.Round(f*1000) / 1000 }

// links returns the best link per subject for a service, across versions.
func (s *Store) links(svc int64) (map[string]*link.Link, error) {
	rows, err := s.db.Query(`SELECT subject, repo, commit_sha, file, line, symbol, method, confidence, detail FROM links WHERE service_id=?
		ORDER BY confidence DESC, updated DESC`, svc)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*link.Link{}
	for rows.Next() {
		var subj string
		var l link.Link
		if err := rows.Scan(&subj, &l.Repo, &l.Commit, &l.File, &l.Line, &l.Symbol, &l.Method, &l.Confidence, &l.Detail); err != nil {
			return nil, err
		}
		if _, ok := out[subj]; !ok {
			out[subj] = &l
		}
	}
	return out, rows.Err()
}

func (s *Store) summaries(where string, args []any, window time.Duration, now time.Time) ([]ServiceSummary, error) {
	rows, err := s.db.Query(`SELECT id, env, cluster, namespace, name, first_seen, last_seen FROM services `+where+` ORDER BY env, name`, args...)
	if err != nil {
		return nil, err
	}
	var out []ServiceSummary
	for rows.Next() {
		var sv ServiceSummary
		var first, last int64
		if err := rows.Scan(&sv.ID, &sv.Env, &sv.Cluster, &sv.Namespace, &sv.Name, &first, &last); err != nil {
			rows.Close()
			return nil, err
		}
		sv.FirstSeen, sv.LastSeen = ms(first), ms(last)
		out = append(out, sv)
	}
	rows.Close()
	since := now.Add(-window).Unix() / 60 * 60
	for i := range out {
		sv := &out[i]
		ir, err := s.db.Query(`SELECT instance, version FROM instances WHERE service_id=? AND last_seen >= ?`, sv.ID, now.Add(-window).UnixMilli())
		if err != nil {
			return nil, err
		}
		insts, vers := map[string]bool{}, map[string]bool{}
		for ir.Next() {
			var in, v string
			ir.Scan(&in, &v)
			insts[in], vers[v] = true, true
		}
		ir.Close()
		sv.Instances = len(insts)
		for v := range vers {
			sv.Versions = append(sv.Versions, v)
		}
		sort.Strings(sv.Versions)
		ops, err := s.opStats(sv.ID, since)
		if err != nil {
			return nil, err
		}
		links, err := s.links(sv.ID)
		if err != nil {
			return nil, err
		}
		var all []int64
		total := int64(0)
		for _, o := range ops {
			if o.Kind != "server" && o.Kind != "consumer" {
				continue
			}
			sv.Endpoints++
			sv.Requests += o.Count
			sv.Errors += o.Errors
			if l := links[fmt.Sprintf("op:%d", o.ID)]; l != nil && l.File != "" {
				sv.LinkedEndpoints++
			}
			// p95 across endpoints: weight each endpoint's p95 by its traffic.
			all = append(all, int64(o.P95Ms*float64(o.Count)))
			total += o.Count
		}
		if sv.Requests > 0 {
			sv.ErrorRate = round(float64(sv.Errors) / float64(sv.Requests))
			var w int64
			for _, x := range all {
				w += x
			}
			sv.P95Ms = round(float64(w) / float64(total))
		}
		var cnt, withTrace sql.NullInt64
		s.db.QueryRow(`SELECT count(*), sum(with_trace), sum(count) FROM log_templates WHERE service_id=?`, sv.ID).Scan(&sv.LogTemplates, &withTrace, &cnt)
		if cnt.Int64 > 0 {
			sv.LogsWithTrace = round(float64(withTrace.Int64) / float64(cnt.Int64))
		}
		// Log lines by level over the same window as the requests: the score
		// describes what the service is doing now, not everything since the
		// engine started counting.
		if lr, err := s.db.Query(`SELECT t.severity, sum(m.count) FROM log_templates t JOIN log_minutes m ON m.template_id = t.id
			WHERE t.service_id = ? AND m.minute >= ? GROUP BY t.severity`, sv.ID, since); err == nil {
			for lr.Next() {
				var sev, n int64
				if lr.Scan(&sev, &n) != nil {
					continue
				}
				switch {
				case sev >= 17:
					sv.LogError += n
				case sev >= 13:
					sv.LogWarn += n
				default:
					sv.LogInfo += n
				}
			}
			lr.Close()
		}
		if len(sv.Versions) == 0 || (len(sv.Versions) == 1 && sv.Versions[0] == "") {
			sv.Warnings = append(sv.Warnings, "service.version is not set: production data cannot be matched to a commit")
		}
		if sv.Env == "" {
			sv.Warnings = append(sv.Warnings, "deployment.environment.name is not set: same-named services in different environments cannot be told apart")
		}
		if sv.LogTemplates > 0 && sv.LogsWithTrace < 0.5 {
			sv.Warnings = append(sv.Warnings, "most logs carry no trace id: log lines cannot be tied to requests")
		}
	}
	return out, nil
}

// Services lists services seen, with stats over window.
func (s *Store) Services(window time.Duration, now time.Time) ([]ServiceSummary, error) {
	return s.summaries("", nil, window, now)
}

// Service returns one service's detail over window.
func (s *Store) Service(id int64, window time.Duration, now time.Time) (*ServiceDetail, error) {
	sums, err := s.summaries("WHERE id = ?", []any{id}, window, now)
	if err != nil {
		return nil, err
	}
	if len(sums) == 0 {
		return nil, sql.ErrNoRows
	}
	d := &ServiceDetail{Summary: sums[0], Endpoints: []OpView{}, Dependencies: []OpView{}, Internal: []OpView{},
		Exceptions: []ExceptionView{}, Logs: []LogView{}, Instances: []InstanceView{}, Metrics: []MetricView{}}
	since := now.Add(-window).Unix() / 60 * 60
	ops, err := s.opStats(id, since)
	if err != nil {
		return nil, err
	}
	links, err := s.links(id)
	if err != nil {
		return nil, err
	}
	opNames := map[int64]string{}
	for _, o := range ops {
		o.Link = links[fmt.Sprintf("op:%d", o.ID)]
		opNames[o.ID] = o.Name
		switch o.Kind {
		case "server", "consumer":
			d.Endpoints = append(d.Endpoints, *o)
		case "client", "producer":
			d.Dependencies = append(d.Dependencies, *o)
		default:
			d.Internal = append(d.Internal, *o)
		}
	}
	for _, l := range [][]OpView{d.Endpoints, d.Dependencies, d.Internal} {
		sort.Slice(l, func(i, j int) bool { return l[i].Count > l[j].Count })
	}
	er, err := s.db.Query(`SELECT e.op_id, o.name, e.type, e.message, e.count, e.last_seen FROM exceptions e JOIN operations o ON o.id = e.op_id
		WHERE e.service_id=? AND e.last_seen >= ? ORDER BY e.count DESC LIMIT 100`, id, now.Add(-window).UnixMilli())
	if err != nil {
		return nil, err
	}
	for er.Next() {
		var op, last int64
		var x ExceptionView
		er.Scan(&op, &x.Operation, &x.Type, &x.Message, &x.Count, &last)
		x.LastSeen = ms(last)
		x.Link = links[fmt.Sprintf("exc:%d:%s", op, x.Type)]
		d.Exceptions = append(d.Exceptions, x)
	}
	er.Close()
	lr, err := s.db.Query(`SELECT id, severity, template, count, with_trace, last_seen FROM log_templates WHERE service_id=? AND last_seen >= ?
		ORDER BY severity DESC, count DESC LIMIT 200`, id, now.Add(-window).UnixMilli())
	if err != nil {
		return nil, err
	}
	for lr.Next() {
		var l LogView
		var last int64
		lr.Scan(&l.ID, &l.Severity, &l.Template, &l.Count, &l.WithTrace, &last)
		l.LastSeen = ms(last)
		l.Link = links[fmt.Sprintf("log:%d", l.ID)]
		d.Logs = append(d.Logs, l)
	}
	lr.Close()
	ir, err := s.db.Query(`SELECT instance, version, language, last_seen FROM instances WHERE service_id=? ORDER BY last_seen DESC LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	for ir.Next() {
		var in InstanceView
		var last int64
		ir.Scan(&in.Instance, &in.Version, &in.Language, &last)
		in.LastSeen = ms(last)
		d.Instances = append(d.Instances, in)
	}
	ir.Close()
	mr, err := s.db.Query(`SELECT name, unit, kind, max(max), (SELECT last FROM metric_minutes m2 WHERE m2.service_id=m.service_id AND m2.name=m.name ORDER BY minute DESC LIMIT 1)
		FROM metric_minutes m WHERE service_id=? AND minute >= ? GROUP BY name ORDER BY name LIMIT 200`, id, since)
	if err != nil {
		return nil, err
	}
	for mr.Next() {
		var m MetricView
		mr.Scan(&m.Name, &m.Unit, &m.Kind, &m.Max, &m.Last)
		d.Metrics = append(d.Metrics, m)
	}
	mr.Close()
	return d, nil
}

// ServiceKeyString renders env/cluster/name for display.
func (s ServiceSummary) ServiceKeyString() string {
	parts := []string{}
	for _, p := range []string{s.Env, s.Cluster, s.Namespace} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(append(parts, s.Name), " / ")
}
