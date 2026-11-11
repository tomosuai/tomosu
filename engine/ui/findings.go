package ui

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

func (s *server) findingsPage(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		http.NotFound(w, r)
		return
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "active"
	}
	if status == "all" {
		status = ""
	}
	fs, err := s.cfg.Runtime.Findings(status, 0)
	data := map[string]any{"Product": brand.DisplayName, "Findings": fs, "Status": s.cfg.Runtime.Status(), "Error": errString(err),
		"Filter": firstOr(r.URL.Query().Get("status"), "active")}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "findings", data)
}

func firstOr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func (s *server) runtimeFindings(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime is not running"})
		return
	}
	svc, _ := strconv.ParseInt(r.URL.Query().Get("service"), 10, 64)
	fs, err := s.cfg.Runtime.Findings(r.URL.Query().Get("status"), svc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": fs})
}

// statRows renders evidence stats in a stable, readable order.
func statRows(m map[string]any) [][2]string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, [2]string{statLabel(k), statValue(k, m[k])})
	}
	return out
}

var statLabels = map[string]string{
	"count": "requests", "requests": "requests", "calls": "calls", "rate_per_min": "per minute", "base_rate_per_min": "per minute before",
	"error_rate": "errors", "base_error_rate": "errors before", "p50_ms": "p50", "p95_ms": "p95", "p99_ms": "p99", "base_p99_ms": "p99 before",
	"slow_share_1000": "slower than 1 s", "share_5xx": "5xx responses", "share_429": "429 responses", "err_avg_ms": "avg failed",
	"ok_avg_ms": "avg succeeded", "calls_per_request": "calls per request", "repeat_share": "requests that repeated the call",
	"fast_retries": "retries under 1 s after a failure", "timeout_share": "timed out", "refused": "refused or reset", "dns_failures": "DNS failures",
	"second_mode_share": "share in the slow group", "second_mode_slower_x": "slow group is slower by", "severity": "level",
	"per_min": "per minute", "base_per_min": "per minute before", "peak_per_min": "peak per minute", "trace_share": "with trace id",
	"logs": "log lines", "base_logs": "log lines before", "error_log_share": "error lines", "base_error_log_share": "error lines before",
	"first": "first", "last": "last", "max": "max", "avg": "average", "growth": "growth", "rising_share": "minutes rising", "minutes": "minutes",
}

func statLabel(k string) string {
	if l, ok := statLabels[k]; ok {
		return l
	}
	return k
}

func statValue(k string, v any) string {
	f, isNum := toFloat(v)
	if !isNum {
		return fmt.Sprint(v)
	}
	switch {
	case len(k) > 3 && k[len(k)-3:] == "_ms":
		if f >= 1000 {
			return fmt.Sprintf("%.1f s", f/1000)
		}
		return fmt.Sprintf("%.0f ms", f)
	case k == "error_rate" || k == "base_error_rate" || k == "repeat_share" || k == "timeout_share" || k == "trace_share" || k == "growth" ||
		k == "rising_share" || k == "error_log_share" || k == "base_error_log_share" || k == "second_mode_share" ||
		(len(k) > 6 && k[:6] == "share_") || (len(k) > 11 && k[:11] == "slow_share_"):
		return fmt.Sprintf("%.1f%%", f*100)
	case k == "second_mode_slower_x":
		return fmt.Sprintf("%.0f×", f)
	case k == "severity":
		return severity(int(f))
	}
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%.2f", f)
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	}
	return 0, false
}

func ev0(f finding.Finding) finding.Evidence {
	if len(f.Evidence) == 0 {
		return finding.Evidence{}
	}
	return f.Evidence[0]
}

var findingsHTML = `{{define "findingcard"}}{{$e := ev0 .}}<div class="card" style="margin-bottom:12px">
<div class="chips" style="margin-top:0"><span class="chip"><strong>{{.Origin.Label}}</strong></span>
<span class="chip {{if eq $e.Status "active"}}warn{{end}}">{{$e.Status}}{{if eq $e.Status "active"}} since {{when $e.FirstSeen}}{{else}} · last seen {{when $e.LastSeen}}{{end}}</span>
<span class="chip">weight {{printf "%.2f" .Weight}}</span><span class="chip code">{{.CheckID}}</span></div>
<h3 style="margin:6px 0 2px;font-size:15px">{{$e.Summary}}</h3>
<div class="muted">{{$e.Service}}{{if $e.Version}} · version {{$e.Version}}{{end}} · {{$e.Window}}</div>
<dl style="margin-top:10px">
<dt>Code</dt><dd>{{if .Location.File}}<span class="code">{{.Location.File}}:{{.Location.StartLine}}</span> <strong>{{.Location.Symbol}}</strong>
<div class="conf">{{$e.LinkMethod}} · confidence {{pct $e.Confidence}} · {{$e.LinkDetail}}</div>{{else}}<span class="conf">{{$e.LinkDetail}}</span>{{end}}</dd>
<dt>Why it matters</dt><dd>{{.Reasoning.WhyItMatters}}</dd>
{{with .Reasoning.WhyThisFix}}<dt>What to do</dt><dd>{{.}}</dd>{{end}}
<dt>Evidence</dt><dd><span class="code">{{range $i, $r := stats $e.Stats}}{{if $i}} · {{end}}{{index $r 0}} <strong>{{index $r 1}}</strong>{{end}}</span></dd>
</dl></div>{{end}}
{{define "findings"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="30"><title>{{.Product}} findings</title>{{template "style"}}</head><body><main style="max-width:1100px">
{{template "nav" "findings"}}
<h1>Findings</h1>
<div class="muted">Runtime signals from your rules matrix that fired on live data, traced to code. Refreshes every 30 seconds.</div>
{{template "statusbar" .Status}}
<nav style="margin:8px 0 12px"><a href="/findings?status=active" {{if eq .Filter "active"}}class="on"{{end}}>Active</a>
<a href="/findings?status=resolved" {{if eq .Filter "resolved"}}class="on"{{end}}>Resolved</a>
<a href="/findings?status=all" {{if eq .Filter "all"}}class="on"{{end}}>All</a></nav>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
{{range .Findings}}{{template "findingcard" .}}{{else}}<div class="card"><span class="muted">No findings here. Signals are evaluated every minute over the last 5 minutes; a fresh engine needs a few minutes of traffic.</span></div>{{end}}
</main></body></html>{{end}}`
