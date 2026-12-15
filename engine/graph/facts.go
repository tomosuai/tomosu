// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Targets runtime signals evaluate against.
const (
	TargetEndpoint = "endpoint" // a request a service serves (server or consumer operation)
	TargetCall     = "call"     // calls from one endpoint (or background work) to one dependency
	TargetLog      = "log"      // a log message template
	TargetService  = "service"  // a whole service
	TargetMetric   = "metric"   // one metric of one instance
)

// ServiceRef identifies a service.
type ServiceRef struct {
	ID        int64  `json:"id"`
	Env       string `json:"env"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// Label renders env / cluster / name.
func (s ServiceRef) Label() string {
	parts := []string{}
	for _, p := range []string{s.Env, s.Cluster, s.Namespace, s.Name} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " / ")
}

// Subject is one thing a runtime signal can fire on, with the facts it is
// judged by. Facts are numbers and names only; no payloads.
type Subject struct {
	Target  string
	Key     string // stable across evaluations
	Service ServiceRef
	Label   string // for people: "POST /checkout → payments"
	// LinkSubject is the links-table subject that locates it in code.
	LinkSubject string
	// Via explains the location, e.g. "called while serving POST /checkout".
	Via   string
	Facts map[string]any
	// Versions running in the window.
	Versions []string
}

// Window describes the evaluation period.
type Window struct {
	Now      time.Time
	Recent   time.Duration // e.g. 5m
	Baseline time.Duration // e.g. 60m, immediately before Recent
	Long     time.Duration // e.g. 30m, for trends
}

func (w Window) minutes() (recentFrom, baseFrom, longFrom, to int64) {
	to = w.Now.Unix()/60*60 + 60
	recentFrom = to - int64(w.Recent/time.Second)
	baseFrom = recentFrom - int64(w.Baseline/time.Second)
	longFrom = to - int64(w.Long/time.Second)
	return
}

// Describe is "last 5m vs the 60m before".
func (w Window) Describe() string {
	return fmt.Sprintf("last %s vs the %s before", short(w.Recent), short(w.Baseline))
}

func short(d time.Duration) string {
	s := d.String()
	s = strings.TrimSuffix(s, "0s")
	return strings.TrimSuffix(s, "0m")
}

func (s *Store) services() (map[int64]ServiceRef, error) {
	rows, err := s.db.Query(`SELECT id, env, cluster, namespace, name FROM services`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]ServiceRef{}
	for rows.Next() {
		var r ServiceRef
		rows.Scan(&r.ID, &r.Env, &r.Cluster, &r.Namespace, &r.Name)
		out[r.ID] = r
	}
	return out, rows.Err()
}

// latency summarizes a histogram.
type latency struct {
	count, errors                     int64
	timeouts, refused, dns, throttled int64
	sum, errSum, max                  float64
	buckets                           []int64
	codes                             map[string]int64
	minutes                           map[int64]bool
}

func newLatency() *latency {
	return &latency{buckets: make([]int64, len(Buckets)), codes: map[string]int64{}, minutes: map[int64]bool{}}
}

func (l *latency) addBuckets(js string) {
	var b []int64
	json.Unmarshal([]byte(js), &b)
	for i := range b {
		if i < len(l.buckets) {
			l.buckets[i] += b[i]
		}
	}
}

func ratio(a, b float64) float64 {
	if b <= 0 {
		return 0
	}
	return math.Round(a/b*10000) / 10000
}

// shareOver is the share of observations above ms (bucket-resolution).
func (l *latency) shareOver(ms float64) float64 {
	var over int64
	for i := range Buckets {
		lb := 0.0
		if i > 0 {
			lb = Buckets[i-1]
		}
		if lb >= ms {
			over += l.buckets[i]
		}
	}
	return ratio(float64(over), float64(l.count))
}

// modes finds two separated peaks in the histogram: the share of
// observations in the smaller peak and how many times slower it is.
func (l *latency) modes() (share, ratioSlow float64) {
	if l.count == 0 {
		return 0, 0
	}
	type peak struct {
		i int
		n int64
	}
	var peaks []peak
	for i, n := range l.buckets {
		if n == 0 {
			continue
		}
		left := i == 0 || l.buckets[i-1] < n
		right := i == len(l.buckets)-1 || l.buckets[i+1] <= n
		if left && right {
			peaks = append(peaks, peak{i, n})
		}
	}
	if len(peaks) < 2 {
		return 0, 0
	}
	sort.Slice(peaks, func(a, b int) bool { return peaks[a].n > peaks[b].n })
	p1, p2 := peaks[0], peaks[1]
	lo, hi := min(p1.i, p2.i), max(p1.i, p2.i)
	if hi-lo < 3 { // need a valley of at least two buckets between them
		return 0, 0
	}
	var valley int64 = math.MaxInt64
	for i := lo + 1; i < hi; i++ {
		valley = min(valley, l.buckets[i])
	}
	if float64(valley) > 0.25*float64(p2.n) {
		return 0, 0
	}
	return ratio(float64(p2.n), float64(l.count)), math.Round(Buckets[hi]/Buckets[lo]*10) / 10
}

func (l *latency) facts(prefix string) map[string]any {
	f := map[string]any{
		prefix + "count": l.count, prefix + "errors": l.errors, prefix + "error_rate": ratio(float64(l.errors), float64(l.count)),
		prefix + "avg_ms": ratio(l.sum, float64(l.count)), prefix + "max_ms": math.Round(l.max),
		prefix + "p50_ms": percentile(l.buckets, l.count, 0.5, l.max), prefix + "p95_ms": percentile(l.buckets, l.count, 0.95, l.max),
		prefix + "p99_ms": percentile(l.buckets, l.count, 0.99, l.max), prefix + "minutes": int64(len(l.minutes)),
	}
	if prefix == "" {
		ok := l.count - l.errors
		f["err_avg_ms"] = ratio(l.errSum, float64(l.errors))
		f["ok_avg_ms"] = ratio(l.sum-l.errSum, float64(ok))
		f["timeouts"], f["timeout_share"] = l.timeouts, ratio(float64(l.timeouts), float64(l.count))
		f["refused"], f["refused_share"] = l.refused, ratio(float64(l.refused), float64(l.count))
		f["dns_failures"] = l.dns
		f["throttled"], f["throttled_share"] = l.throttled, ratio(float64(l.throttled), float64(l.count))
		var c5, c4 int64
		for k, n := range l.codes {
			if len(k) == 3 && k[0] == '5' {
				c5 += n
			}
			if len(k) == 3 && k[0] == '4' {
				c4 += n
			}
		}
		f["share_5xx"], f["share_4xx"] = ratio(float64(c5), float64(l.count)), ratio(float64(c4), float64(l.count))
		for _, c := range []string{"429", "500", "502", "503", "504"} {
			f["share_"+c] = ratio(float64(l.codes[c]), float64(l.count))
		}
		f["slow_share_500"], f["slow_share_1000"], f["slow_share_2000"] = l.shareOver(500), l.shareOver(1000), l.shareOver(2000)
		f["second_mode_share"], f["second_mode_slower_x"] = l.modes()
	}
	for k, v := range breakdown(prefix, l.codes, l.count) {
		f[k] = v
	}
	return f
}

// Subjects returns the subjects of a target with their facts.
func (s *Store) Subjects(target string, w Window) ([]Subject, error) {
	switch target {
	case TargetEndpoint:
		return s.endpointSubjects(w)
	case TargetCall:
		return s.callSubjects(w)
	case TargetLog:
		return s.logSubjects(w)
	case TargetService:
		return s.serviceSubjects(w)
	case TargetMetric:
		return s.metricSubjects(w)
	}
	return nil, fmt.Errorf("unknown runtime target %q", target)
}

func (s *Store) versions(svc int64, w Window) []string {
	rows, err := s.db.Query(`SELECT DISTINCT version FROM instances WHERE service_id=? AND last_seen >= ?`, svc, w.Now.Add(-w.Recent).UnixMilli())
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		rows.Scan(&v)
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func (s *Store) endpointSubjects(w Window) ([]Subject, error) {
	recentFrom, baseFrom, _, _ := w.minutes()
	svcs, err := s.services()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT o.id, o.service_id, o.kind, o.system, o.name, m.minute, m.version, m.count, m.errors, m.sum_ms, m.max_ms, m.buckets, m.codes,
		m.err_sum_ms, m.timeouts, m.refused, m.dns, m.throttled
		FROM operations o JOIN op_minutes m ON m.op_id = o.id WHERE o.kind IN ('server','consumer') AND m.minute >= ?`, baseFrom)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type acc struct {
		svc                int64
		kind, system, name string
		recent, base       *latency
		byVersion          map[string][2]int64 // recent count, errors
		// Per version, for deploy comparisons: recent and baseline count,
		// errors and summed milliseconds, and the error types seen.
		verRecent, verBase verStats
	}
	by := map[int64]*acc{}
	for rows.Next() {
		var id, svc, minute, count, errs, to, rf, dns, th int64
		var kind, system, name, version, bs, cs string
		var sum, mx, errSum float64
		if err := rows.Scan(&id, &svc, &kind, &system, &name, &minute, &version, &count, &errs, &sum, &mx, &bs, &cs, &errSum, &to, &rf, &dns, &th); err != nil {
			return nil, err
		}
		a := by[id]
		if a == nil {
			a = &acc{svc: svc, kind: kind, system: system, name: name, recent: newLatency(), base: newLatency(), byVersion: map[string][2]int64{},
				verRecent: verStats{}, verBase: verStats{}}
			by[id] = a
		}
		l := a.base
		vs := a.verBase
		if minute >= recentFrom {
			l = a.recent
			vs = a.verRecent
			v := a.byVersion[version]
			a.byVersion[version] = [2]int64{v[0] + count, v[1] + errs}
		}
		vs.add(version, count, errs, sum, cs)
		l.count += count
		l.errors += errs
		l.sum += sum
		l.errSum += errSum
		l.max = math.Max(l.max, mx)
		l.timeouts += to
		l.refused += rf
		l.dns += dns
		l.throttled += th
		l.addBuckets(bs)
		var c map[string]int64
		json.Unmarshal([]byte(cs), &c)
		for k, n := range c {
			l.codes[k] += n
		}
		l.minutes[minute] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	inst, instances := s.instanceErrors(w)
	var out []Subject
	for id, a := range by {
		if a.recent.count == 0 && a.base.count == 0 {
			continue
		}
		f := a.recent.facts("")
		for k, v := range a.base.facts("base_") {
			f[k] = v
		}
		f["name"], f["kind"], f["system"] = a.name, a.kind, a.system
		for k, v := range versionFacts(a.byVersion) {
			f[k] = v
		}
		for k, v := range deployFacts(a.verRecent, a.verBase) {
			f[k] = v
		}
		for k, v := range instanceFacts(inst[id], instances[a.svc]) {
			f[k] = v
		}
		f["rate_per_min"] = ratio(float64(a.recent.count), w.Recent.Minutes())
		f["base_rate_per_min"] = ratio(float64(a.base.count), w.Baseline.Minutes())
		sv := svcs[a.svc]
		out = append(out, Subject{Target: TargetEndpoint, Key: fmt.Sprintf("endpoint:%d", id), Service: sv, Label: a.name,
			LinkSubject: fmt.Sprintf("op:%d", id), Facts: f, Versions: s.versions(a.svc, w)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, rows.Err()
}

func (s *Store) callSubjects(w Window) ([]Subject, error) {
	recentFrom, baseFrom, _, _ := w.minutes()
	svcs, err := s.services()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT e.caller_op, e.callee_op, coalesce(c.name, ''), d.service_id, d.kind, d.system, d.name, d.peer, e.minute,
		e.parents, e.calls, e.errors, e.timeouts, e.refused, e.dns, e.c429, e.c5xx, e.sum_ms, e.err_sum_ms, e.max_ms, e.buckets,
		e.repeat_parents, e.fast_retries, e.max_per_request, e.c4xx, e.permanent, e.retries_after_permanent, e.failed, e.codes
		FROM edge_minutes e JOIN operations d ON d.id = e.callee_op LEFT JOIN operations c ON c.id = e.caller_op WHERE e.minute >= ?`, baseFrom)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type acc struct {
		svc                               int64
		caller, kind, system, name, peer  string
		recent, base                      *latency
		parents, baseParents, baseCalls   int64
		repeats, fast, maxPer, c5xx, c429 int64
		c4xx, permanent, rap, failed      int64
	}
	type key struct{ caller, callee int64 }
	by := map[key]*acc{}
	for rows.Next() {
		var caller, callee, svc, minute, parents, calls, errs, to, rf, dns, c429, c5xx, rp, fr, mpr int64
		var c4xx, perm, rap, failed int64
		var callerName, kind, system, name, peer, bs, cs string
		var sum, errSum, mx float64
		if err := rows.Scan(&caller, &callee, &callerName, &svc, &kind, &system, &name, &peer, &minute, &parents, &calls, &errs, &to, &rf, &dns,
			&c429, &c5xx, &sum, &errSum, &mx, &bs, &rp, &fr, &mpr, &c4xx, &perm, &rap, &failed, &cs); err != nil {
			return nil, err
		}
		k := key{caller, callee}
		a := by[k]
		if a == nil {
			a = &acc{svc: svc, caller: callerName, kind: kind, system: system, name: name, peer: peer, recent: newLatency(), base: newLatency()}
			by[k] = a
		}
		l := a.base
		if minute >= recentFrom {
			l = a.recent
			a.parents += parents
			a.repeats += rp
			a.fast += fr
			a.maxPer = max(a.maxPer, mpr)
			a.c5xx += c5xx
			a.c429 += c429
			a.c4xx += c4xx
			a.permanent += perm
			a.rap += rap
			a.failed += failed
		} else {
			a.baseParents += parents
			a.baseCalls += calls
		}
		l.count += calls
		l.errors += errs
		l.sum += sum
		l.errSum += errSum
		l.max = math.Max(l.max, mx)
		l.timeouts += to
		l.refused += rf
		l.dns += dns
		l.throttled += c429
		l.addBuckets(bs)
		var codes map[string]int64
		json.Unmarshal([]byte(cs), &codes)
		for c, n := range codes {
			l.codes[c] += n
		}
		l.minutes[minute] = true
	}
	var out []Subject
	for k, a := range by {
		if a.recent.count == 0 {
			continue
		}
		f := a.recent.facts("")
		for kk, v := range a.base.facts("base_") {
			f[kk] = v
		}
		f["share_5xx"] = ratio(float64(a.c5xx), float64(a.recent.count))
		f["share_429"] = ratio(float64(a.c429), float64(a.recent.count))
		f["share_4xx"] = ratio(float64(a.c4xx), float64(a.recent.count))
		f["permanent"], f["permanent_share"] = a.permanent, ratio(float64(a.permanent), float64(a.recent.count))
		f["retries_after_permanent"] = a.rap
		f["failed_share"] = ratio(float64(a.failed), float64(a.recent.count))
		provider := ""
		if strings.HasPrefix(a.system, "genai:") {
			provider = strings.TrimPrefix(a.system, "genai:")
		}
		f["caller"], f["in_request"] = a.caller, k.caller != 0
		f["callee"], f["callee_kind"], f["system"], f["peer"], f["provider"] = a.name, a.kind, a.system, a.peer, provider
		f["is_db"] = strings.HasPrefix(a.system, "db:")
		f["is_cache"] = a.system == "db:redis" || a.system == "db:memcached"
		f["is_genai"] = provider != ""
		f["requests"], f["calls"] = a.parents, a.recent.count
		f["calls_per_request"] = ratio(float64(a.recent.count), float64(a.parents))
		f["base_calls_per_request"] = ratio(float64(a.baseCalls), float64(a.baseParents))
		f["repeat_share"] = ratio(float64(a.repeats), float64(a.parents))
		f["fast_retries"], f["max_calls_per_request"] = a.fast, a.maxPer
		target := a.name
		if a.peer != "" {
			target += " → " + a.peer
		}
		label, via := target, ""
		if k.caller != 0 {
			label = a.caller + " → " + target
			via = "called while serving " + a.caller
		}
		linkSubj := fmt.Sprintf("op:%d", k.callee)
		if k.caller != 0 {
			linkSubj = fmt.Sprintf("op:%d", k.caller)
		}
		out = append(out, Subject{Target: TargetCall, Key: fmt.Sprintf("call:%d:%d", k.caller, k.callee), Service: svcs[a.svc], Label: label,
			LinkSubject: linkSubj, Via: via, Facts: f, Versions: s.versions(a.svc, w)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, rows.Err()
}

var placeholderRe = regexp.MustCompile(`<(email|secret|jwt|ip|uuid|url|hex|num|str)>`)

func (s *Store) logSubjects(w Window) ([]Subject, error) {
	recentFrom, baseFrom, _, _ := w.minutes()
	svcs, err := s.services()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT t.id, t.service_id, t.severity, t.template, t.count, t.with_trace, t.exc_type, t.exc_message, m.minute, m.version, m.count
		FROM log_templates t JOIN log_minutes m ON m.template_id = t.id WHERE m.minute >= ?`, baseFrom)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type acc struct {
		svc                int64
		sev                int
		tpl                string
		excType, excMsg    string
		total, withTrace   int64
		recent, base       int64
		recentMin, peakMin map[int64]int64
		recentVer          map[string]int64
	}
	by := map[int64]*acc{}
	// Every log line a service wrote, by version, in each window: a version
	// that logs now and logged nothing in the baseline started in the recent
	// window (a deploy).
	svcRecent, svcBase := map[int64]map[string]int64{}, map[int64]map[string]int64{}
	bump := func(m map[int64]map[string]int64, svc int64, v string, n int64) {
		if m[svc] == nil {
			m[svc] = map[string]int64{}
		}
		m[svc][v] += n
	}
	for rows.Next() {
		var id, svc, total, wt, minute, n int64
		var sev int
		var tpl, excType, excMsg, ver string
		if err := rows.Scan(&id, &svc, &sev, &tpl, &total, &wt, &excType, &excMsg, &minute, &ver, &n); err != nil {
			return nil, err
		}
		a := by[id]
		if a == nil {
			a = &acc{svc: svc, sev: sev, tpl: tpl, excType: excType, excMsg: excMsg, total: total, withTrace: wt,
				recentMin: map[int64]int64{}, recentVer: map[string]int64{}}
			by[id] = a
		}
		if minute >= recentFrom {
			a.recent += n
			a.recentMin[minute] += n
			a.recentVer[ver] += n
			bump(svcRecent, svc, ver, n)
		} else {
			a.base += n
			bump(svcBase, svc, ver, n)
		}
	}
	newVer := map[int64]string{}
	for svc, rec := range svcRecent {
		newVer[svc] = newLogVersion(rec, svcBase[svc])
	}
	var out []Subject
	for id, a := range by {
		if a.recent == 0 {
			continue
		}
		var peak int64
		for _, n := range a.recentMin {
			peak = max(peak, n)
		}
		var ph []any
		seen := map[string]bool{}
		for _, m := range placeholderRe.FindAllStringSubmatch(a.tpl, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				ph = append(ph, m[1])
			}
		}
		if ph == nil {
			ph = []any{}
		}
		f := map[string]any{
			"template": a.tpl, "severity": int64(a.sev), "is_error": a.sev >= 17, "is_warning": a.sev >= 13 && a.sev < 17, "is_fatal": a.sev >= 21,
			"count": a.recent, "base_count": a.base, "per_min": ratio(float64(a.recent), w.Recent.Minutes()),
			"base_per_min": ratio(float64(a.base), w.Baseline.Minutes()), "peak_per_min": peak,
			"trace_share": ratio(float64(a.withTrace), float64(a.total)), "placeholders": ph,
			"exception_type": a.excType, "exception_message": a.excMsg,
		}
		// The release comparison: how much of this message came from a
		// version that started in the recent window, and how much from the
		// versions already running.
		nv := newVer[a.svc]
		f["new_version"], f["new_version_count"], f["old_version_count"] = nv, int64(0), a.recent
		if nv != "" {
			f["new_version_count"], f["old_version_count"] = a.recentVer[nv], a.recent-a.recentVer[nv]
		}
		out = append(out, Subject{Target: TargetLog, Key: fmt.Sprintf("log:%d", id), Service: svcs[a.svc], Label: a.tpl,
			LinkSubject: fmt.Sprintf("log:%d", id), Facts: f, Versions: s.versions(a.svc, w)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, rows.Err()
}

// newLogVersion is the version of a service that started logging in the
// recent window: it logged recently, logged nothing in the baseline, and the
// baseline had another named version logging. With several, the one that
// logged most (ties by name); "" when there is none. It is the same notion of
// a new version as deployFacts uses for endpoints, counted on log lines.
func newLogVersion(recent, base map[string]int64) string {
	old := false
	for v, n := range base {
		if v != "" && n > 0 {
			old = true
			break
		}
	}
	if !old {
		return ""
	}
	nv, best := "", int64(0)
	for v, n := range recent {
		if v == "" || n == 0 || base[v] > 0 {
			continue
		}
		if n > best || (n == best && v < nv) {
			nv, best = v, n
		}
	}
	return nv
}

func (s *Store) serviceSubjects(w Window) ([]Subject, error) {
	recentFrom, baseFrom, _, _ := w.minutes()
	svcs, err := s.services()
	if err != nil {
		return nil, err
	}
	type acc struct {
		req, baseReq, errReq, baseErrReq     int64
		logs, baseLogs, errLogs, baseErrLogs int64
		spans, baseSpans                     int64
	}
	by := map[int64]*acc{}
	get := func(id int64) *acc {
		if by[id] == nil {
			by[id] = &acc{}
		}
		return by[id]
	}
	rows, err := s.db.Query(`SELECT o.service_id, o.kind, m.minute, m.count, m.errors FROM operations o JOIN op_minutes m ON m.op_id = o.id WHERE m.minute >= ?`, baseFrom)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var svc, minute, n, e int64
		var kind string
		rows.Scan(&svc, &kind, &minute, &n, &e)
		a := get(svc)
		recent := minute >= recentFrom
		if recent {
			a.spans += n
		} else {
			a.baseSpans += n
		}
		if kind == "server" || kind == "consumer" {
			if recent {
				a.req += n
				a.errReq += e
			} else {
				a.baseReq += n
				a.baseErrReq += e
			}
		}
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT t.service_id, t.severity, m.minute, m.count FROM log_templates t JOIN log_minutes m ON m.template_id = t.id WHERE m.minute >= ?`, baseFrom)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var svc, minute, n int64
		var sev int
		rows.Scan(&svc, &sev, &minute, &n)
		a := get(svc)
		if minute >= recentFrom {
			a.logs += n
			if sev >= 17 {
				a.errLogs += n
			}
		} else {
			a.baseLogs += n
			if sev >= 17 {
				a.baseErrLogs += n
			}
		}
	}
	rows.Close()
	var out []Subject
	for id, a := range by {
		sv := svcs[id]
		f := map[string]any{
			"requests": a.req, "base_requests": a.baseReq,
			"rate_per_min": ratio(float64(a.req), w.Recent.Minutes()), "base_rate_per_min": ratio(float64(a.baseReq), w.Baseline.Minutes()),
			"error_rate": ratio(float64(a.errReq), float64(a.req)), "base_error_rate": ratio(float64(a.baseErrReq), float64(a.baseReq)),
			"spans": a.spans, "base_spans": a.baseSpans,
			"logs": a.logs, "base_logs": a.baseLogs, "error_logs": a.errLogs, "base_error_logs": a.baseErrLogs,
			"log_rate_per_min": ratio(float64(a.logs), w.Recent.Minutes()), "base_log_rate_per_min": ratio(float64(a.baseLogs), w.Baseline.Minutes()),
			"error_log_share": ratio(float64(a.errLogs), float64(a.logs)), "base_error_log_share": ratio(float64(a.baseErrLogs), float64(a.baseLogs)),
			"name": sv.Name,
		}
		out = append(out, Subject{Target: TargetService, Key: fmt.Sprintf("service:%d", id), Service: sv, Label: sv.Label(),
			Facts: f, Versions: s.versions(id, w)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (s *Store) metricSubjects(w Window) ([]Subject, error) {
	_, _, longFrom, _ := w.minutes()
	recentFrom := w.Now.Add(-w.Recent).Unix() / 60 * 60
	svcs, err := s.services()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT service_id, instance, name, unit, kind, minute, count, sum, min, max, last, monotonic FROM metric_minutes WHERE minute >= ? ORDER BY minute`, longFrom)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type acc struct {
		svc                  int64
		instance, name, unit string
		kind                 string
		monotonic            bool
		lasts                []float64
		recentSum, recentN   float64
		max, last, first     float64
	}
	type key struct {
		svc            int64
		instance, name string
	}
	by := map[key]*acc{}
	for rows.Next() {
		var svc, minute, count int64
		var instance, name, unit, kind string
		var sum, mn, mx, last float64
		var monotonic bool
		if err := rows.Scan(&svc, &instance, &name, &unit, &kind, &minute, &count, &sum, &mn, &mx, &last, &monotonic); err != nil {
			return nil, err
		}
		k := key{svc, instance, name}
		a := by[k]
		if a == nil {
			a = &acc{svc: svc, instance: instance, name: name, unit: unit, kind: kind, first: last, max: math.Inf(-1)}
			by[k] = a
		}
		a.lasts = append(a.lasts, last)
		a.last, a.max = last, math.Max(a.max, mx)
		a.monotonic = a.monotonic || monotonic
		if minute >= recentFrom && count > 0 {
			a.recentSum += sum
			a.recentN += float64(count)
		}
	}
	var out []Subject
	for k, a := range by {
		if a.recentN == 0 {
			continue
		}
		ups := 0
		for i := 1; i < len(a.lasts); i++ {
			if a.lasts[i] > a.lasts[i-1] {
				ups++
			}
		}
		rising := 0.0
		if len(a.lasts) > 1 {
			rising = ratio(float64(ups), float64(len(a.lasts)-1))
		}
		// Change per minute, for counters such as expired keys or restarts:
		// the average and the largest one-minute increase, and how many times
		// larger the largest is than the average (bursts). A drop is a counter
		// reset, so the new value is the increase.
		var dSum, dMax float64
		for i := 1; i < len(a.lasts); i++ {
			d := a.lasts[i] - a.lasts[i-1]
			if d < 0 {
				d = a.lasts[i]
			}
			dSum += d
			dMax = math.Max(dMax, d)
		}
		dAvg := ratio(dSum, float64(len(a.lasts)-1))
		// An attributed series is stored as name{k=v,...}: `name` stays the
		// metric's own name, so name patterns keep matching, `series` is the
		// whole series and `attrs` its attributes (empty for a bare metric).
		name, attrs := ParseSeries(a.name)
		am := make(map[string]any, len(attrs))
		for ak, av := range attrs {
			am[ak] = av
		}
		f := map[string]any{"name": name, "series": a.name, "attrs": am, "monotonic": a.monotonic, "unit": a.unit, "kind": a.kind, "instance": a.instance,
			"avg": ratio(a.recentSum, a.recentN), "last": a.last, "max": a.max, "first": a.first,
			"growth": ratio(a.last-a.first, math.Abs(a.first)), "rising_share": rising, "minutes": int64(len(a.lasts)),
			"delta_avg": dAvg, "delta_max": dMax, "burst_x": ratio(dMax, dAvg)}
		out = append(out, Subject{Target: TargetMetric, Key: fmt.Sprintf("metric:%d:%s:%s", k.svc, k.instance, k.name), Service: svcs[a.svc],
			Label: a.name + " on " + firstNonEmpty(a.instance, "(unnamed instance)"), Facts: f, Versions: s.versions(a.svc, w)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, rows.Err()
}

// LinkFor returns the best link for a subject's location, if any.
func (s *Store) LinkFor(svc int64, linkSubject string) (*LinkRow, error) {
	if linkSubject == "" {
		return nil, nil
	}
	var l LinkRow
	err := s.db.QueryRow(`SELECT version, repo, commit_sha, file, line, symbol, method, confidence, detail FROM links
		WHERE service_id=? AND subject=? ORDER BY confidence DESC, updated DESC LIMIT 1`, svc, linkSubject).
		Scan(&l.Version, &l.Repo, &l.Commit, &l.File, &l.Line, &l.Symbol, &l.Method, &l.Confidence, &l.Detail)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &l, err
}

// LinkRow is a stored link.
type LinkRow struct {
	Version, Repo, Commit, File, Symbol, Method, Detail string
	Line                                                int
	Confidence                                          float64
}

// versionFacts compare the versions an endpoint served in the recent window:
// one release failing while the others are fine.
func versionFacts(by map[string][2]int64) map[string]any {
	rates := map[string]any{}
	worst, best, worstV := -1.0, 2.0, ""
	for v, c := range by {
		if c[0] == 0 {
			continue
		}
		r := ratio(float64(c[1]), float64(c[0]))
		rates[v] = r
		if r > worst {
			worst, worstV = r, v
		}
		if r < best {
			best = r
		}
	}
	if len(rates) == 0 {
		worst, best = 0, 0
	}
	return map[string]any{"versions_seen": int64(len(rates)), "version_error_rates": rates,
		"worst_version": worstV, "worst_version_error_rate": worst, "best_version_error_rate": best}
}

// verStat is one version's traffic in one window of an endpoint.
type verStat struct {
	count, errors int64
	sumMS         float64
	types         map[string]int64 // error types (type:<name> keys, without the prefix)
}

type verStats map[string]*verStat

func (m verStats) add(version string, count, errs int64, sum float64, codes string) {
	v := m[version]
	if v == nil {
		v = &verStat{types: map[string]int64{}}
		m[version] = v
	}
	v.count += count
	v.errors += errs
	v.sumMS += sum
	if codes == "" {
		return
	}
	var c map[string]int64
	if json.Unmarshal([]byte(codes), &c) != nil {
		return
	}
	for k, n := range c {
		if t, ok := strings.CutPrefix(k, "type:"); ok {
			v.types[t] += n
		}
	}
}

// deployFacts compare a version that started serving in the recent window
// with the versions that served the baseline: what a deploy changed (R12).
// A "new" version is one with recent traffic and none in the baseline while
// the baseline had other versions; with several, the busiest. The facts are
// empty strings and zeros when nothing new is serving.
//
//	new_version               the new version, or ""
//	new_version_count         its recent requests
//	new_version_error_rate    its recent error rate
//	new_version_avg_ms        its recent average duration
//	old_version_error_rate    the baseline versions' error rate
//	old_version_avg_ms        the baseline versions' average duration
//	new_error_types           error types the new version raised that no
//	                          baseline version did
func deployFacts(recent, base verStats) map[string]any {
	f := map[string]any{"new_version": "", "new_version_count": int64(0), "new_version_error_rate": 0.0, "new_version_avg_ms": 0.0,
		"old_version_error_rate": 0.0, "old_version_avg_ms": 0.0, "new_error_types": []any{}}
	var oldCount, oldErr int64
	var oldSum float64
	oldTypes := map[string]bool{}
	for v, st := range base {
		if v == "" || st.count == 0 {
			continue
		}
		oldCount += st.count
		oldErr += st.errors
		oldSum += st.sumMS
		for t := range st.types {
			oldTypes[t] = true
		}
	}
	if oldCount == 0 {
		return f
	}
	var nv string
	var best *verStat
	for v, st := range recent {
		if v == "" || st.count == 0 {
			continue
		}
		if b := base[v]; b != nil && b.count > 0 {
			continue
		}
		if best == nil || st.count > best.count || (st.count == best.count && v < nv) {
			nv, best = v, st
		}
	}
	f["old_version_error_rate"] = ratio(float64(oldErr), float64(oldCount))
	f["old_version_avg_ms"] = ratio(oldSum, float64(oldCount))
	if best == nil {
		return f
	}
	f["new_version"], f["new_version_count"] = nv, best.count
	f["new_version_error_rate"] = ratio(float64(best.errors), float64(best.count))
	f["new_version_avg_ms"] = ratio(best.sumMS, float64(best.count))
	var types []string
	for t := range best.types {
		if !oldTypes[t] {
			types = append(types, t)
		}
	}
	sort.Strings(types)
	nt := []any{}
	for _, t := range types {
		nt = append(nt, t)
	}
	f["new_error_types"] = nt
	return f
}

// instanceFacts say whether an endpoint's errors come from one instance.
// Error spans are always kept, so counting them by instance is exact;
// instances is how many instances the service ran in the window.
func instanceFacts(errs map[string]int64, instances int64) map[string]any {
	var total, top int64
	for _, n := range errs {
		total += n
		top = max(top, n)
	}
	return map[string]any{"service_instances": instances, "error_instances": int64(len(errs)),
		"top_instance_error_share": ratio(float64(top), float64(total))}
}

// instanceErrors counts recent error spans per operation and instance, and
// the instances each service ran in the recent window.
func (s *Store) instanceErrors(w Window) (map[int64]map[string]int64, map[int64]int64) {
	from := w.Now.Add(-w.Recent).UnixMilli()
	errs := map[int64]map[string]int64{}
	if rows, err := s.db.Query(`SELECT op_id, instance, COUNT(*) FROM spans WHERE error = 1 AND start >= ? GROUP BY op_id, instance`, from); err == nil {
		for rows.Next() {
			var op, n int64
			var inst string
			if rows.Scan(&op, &inst, &n) == nil {
				if errs[op] == nil {
					errs[op] = map[string]int64{}
				}
				errs[op][inst] = n
			}
		}
		rows.Close()
	}
	instances := map[int64]int64{}
	if rows, err := s.db.Query(`SELECT service_id, COUNT(DISTINCT instance) FROM instances WHERE last_seen >= ? GROUP BY service_id`, from); err == nil {
		for rows.Next() {
			var svc, n int64
			if rows.Scan(&svc, &n) == nil {
				instances[svc] = n
			}
		}
		rows.Close()
	}
	return errs, instances
}
