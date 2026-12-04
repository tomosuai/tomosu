// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strconv"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// Runtime is what `run` exposes to the UI. Everything it returns is already
// redacted.
type Runtime interface {
	Services() ([]graph.ServiceSummary, error)
	Service(id int64) (*graph.ServiceDetail, error)
	// Findings returns runtime findings; status "" means all.
	Findings(status string, serviceID int64) ([]finding.Finding, error)
	// Status describes ingest, load mode, drops, storage and code indexes.
	Status() RuntimeStatus
}

// RuntimeStatus is the engine's health as shown on every page.
type RuntimeStatus struct {
	Mode      string `json:"mode"`
	WarmingUp bool   `json:"warming_up"`
	Uptime    string `json:"uptime"`
	Received  uint64 `json:"items_received"`
	Accepted  uint64 `json:"items_accepted"`
	Dropped   uint64 `json:"items_dropped"`
	// Paused is set while run.ingest is paused; DroppedPaused counts what
	// was dropped because of it (also in Dropped).
	Paused         bool    `json:"ingest_paused,omitempty"`
	DroppedPaused  uint64  `json:"items_dropped_paused,omitempty"`
	QueueFill      float64 `json:"queue_fill"`
	LastReceived   string  `json:"last_received,omitempty"`
	Indexes        int     `json:"code_indexes"`
	IndexErrors    int     `json:"code_index_errors"`
	RulesVersion   string  `json:"rules_version"`
	Signals        int     `json:"runtime_signals"`
	ActiveFindings int     `json:"active_findings"`
	Detail         any     `json:"detail"`
	// OTLP says where collectors send data, and what has arrived.
	OTLP *OTLPInfo `json:"otlp,omitempty"`
}

// OTLPInfo is the engine's OpenTelemetry (OTLP) receiver.
type OTLPInfo struct {
	Listen        string `json:"listen"`
	GRPCPort      string `json:"grpc_port,omitempty"`
	HTTPPort      string `json:"http_port,omitempty"`
	TokenRequired bool   `json:"token_required"`
	Spans         uint64 `json:"spans"`
	Logs          uint64 `json:"logs"`
	Points        uint64 `json:"metric_points"`
	Services      int    `json:"services"`
}

func severity(n int) string {
	switch {
	case n >= 21:
		return "fatal"
	case n >= 17:
		return "error"
	case n >= 13:
		return "warn"
	case n >= 9:
		return "info"
	case n >= 5:
		return "debug"
	}
	return "trace"
}

// root sends the console's start page to Runtime when the engine is
// running, and shows the rules page otherwise (a scan or rules-only console).
func (s *server) root(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		s.page(w, r)
		return
	}
	http.Redirect(w, r, "/runtime", http.StatusFound)
}

func (s *server) home(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		s.page(w, r)
		return
	}
	svcs, err := s.cfg.Runtime.Services()
	pg := paginate(r.URL.Query(), "page", len(svcs), 25)
	data := map[string]any{"Product": brand.DisplayName, "PRI": s.priView(), "Services": pageOf(svcs, pg), "Pager": pg, "Status": s.cfg.Runtime.Status(), "Error": errString(err)}
	if s.cfg.Recs != nil {
		data["Fixes"], data["RecsOn"] = s.fixCounts(r), true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "services", data)
}

func (s *server) servicePage(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	d, err := s.cfg.Runtime.Service(id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	fs, ferr := s.cfg.Runtime.Findings("active", id)
	if err == nil {
		err = ferr
	}
	data := map[string]any{"Product": brand.DisplayName, "PRI": s.priView(), "D": d, "Findings": fs, "Status": s.cfg.Runtime.Status(), "Error": errString(err), "GraphOn": s.cfg.Graph != nil}
	if s.cfg.Recs != nil && d != nil {
		cards, total, n := s.serviceFixes(r, d.Summary.ServiceKeyString())
		data["Fixes"], data["FixTotal"], data["FixCount"], data["RecsOn"] = cards, total, n, true
		data["AutoFix"] = map[string]any{"ID": id, "On": total > 0}
		q := r.URL.Query()
		data["Done"], data["NA"], data["NR"], data["SkippedN"] = q.Get("done"), q.Get("na"), q.Get("nr"), q.Get("skipped")
		data["PR"], data["PRNote"], data["Problem"] = safeURL(q.Get("pr")), q.Get("prnote"), q.Get("problem")
		data["Gate"] = s.gates.get(q.Get("gate"))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.ExecuteTemplate(w, "service", data)
}

// fixCount is how many open recommendations carry a service's production
// evidence, and how many of them carry a code change. Version fingerprints
// what is to fix (which recommendations, and how each would be fixed), so
// the page can mark the report as new when it changes.
type fixCount struct {
	All, Change int
	Version     string
}

func (s *server) fixCounts(r *http.Request) map[string]fixCount {
	items, _ := s.cfg.Recs.List(r.Context(), book.Filter{View: "open"})
	out := map[string]fixCount{}
	keys := map[string][]string{}
	for _, it := range items {
		if it.Origin == finding.OriginPreMerge {
			continue
		}
		seen := map[string]bool{}
		for _, e := range it.Evidence {
			if e.Service == "" || seen[e.Service] {
				continue
			}
			seen[e.Service] = true
			c := out[e.Service]
			c.All++
			if it.Fix.HasChange() {
				c.Change++
			}
			out[e.Service] = c
			keys[e.Service] = append(keys[e.Service], fixKey(it.Finding))
		}
	}
	for svc, ks := range keys {
		c := out[svc]
		c.Version = fixVersion(ks)
		out[svc] = c
	}
	return out
}

// fixKey is what makes a recommendation "updated" for the report marker:
// the finding, its origin and how it would be fixed. Times and counts that
// change on every refresh are left out.
func fixKey(f finding.Finding) string {
	k := f.ID + "|" + string(f.Origin)
	if f.Fix != nil {
		k += "|" + string(f.Fix.Kind)
		if f.Fix.HasChange() {
			k += "|change"
		}
	}
	return k
}

func fixVersion(keys []string) string {
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// serviceFixes is what to fix for one service: every open recommendation
// carrying its production evidence, after the runtime investigation routed
// each signal to its cause, with how many carry a code
// change.
func (s *server) serviceFixes(r *http.Request, service string) ([]ruleCard, int, int) {
	mine := s.serviceItems(r, service)
	n := 0
	for _, it := range mine {
		if it.Fix.HasChange() {
			n++
		}
	}
	cards := ruleCards(mine, s.app() != nil, graph.RejectReasons, s.prsByFinding(), s.categoryNames())
	withConfidence(cards, s.histories(r.Context()))
	return cards, len(mine), n
}

// serviceItems is every open recommendation carrying one service's
// production evidence: what that service's To fix counts.
func (s *server) serviceItems(r *http.Request, service string) []book.Item {
	items, _ := s.cfg.Recs.List(r.Context(), book.Filter{View: "open"})
	var mine []book.Item
	for _, it := range items {
		if it.Origin == finding.OriginPreMerge {
			continue
		}
		for _, e := range it.Evidence {
			if e.Service == service {
				mine = append(mine, it)
				break
			}
		}
	}
	return mine
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *server) runtimeStatus(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime is not running (start the engine with run)"})
		return
	}
	writeJSON(w, http.StatusOK, s.cfg.Runtime.Status())
}

func (s *server) runtimeServices(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime is not running"})
		return
	}
	svcs, err := s.cfg.Runtime.Services()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if svcs == nil {
		svcs = []graph.ServiceSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": svcs})
}

func (s *server) runtimeService(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Runtime == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime is not running"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such service"})
		return
	}
	d, err := s.cfg.Runtime.Service(id)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such service"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, d)
}

const statusBar = `{{define "statusbar"}}<div class="chips">
<span class="chip">load mode: <strong class="{{if ne .Mode "normal"}}warn{{end}}">{{.Mode}}</strong></span>
{{if .WarmingUp}}<span class="chip">warming up</span>{{end}}
<span class="chip">received {{.Received}} · accepted {{.Accepted}}{{if .Dropped}} · <span class="warn">dropped {{.Dropped}}</span>{{end}}</span>
<span class="chip">last data {{if .LastReceived}}{{.LastReceived}}{{else}}never{{end}}</span>
<span class="chip"><a href="/findings">{{.ActiveFindings}} active finding{{if ne .ActiveFindings 1}}s{{end}}</a> · {{.Signals}} runtime signals · rules {{.RulesVersion}}</span>
<span class="chip">{{.Indexes}} code index{{if ne .Indexes 1}}es{{end}}{{if .IndexErrors}} · <span class="warn">{{.IndexErrors}} unreadable</span>{{end}}</span>
<span class="chip">up {{.Uptime}}</span></div>{{end}}`

const linkCell = `{{define "link"}}{{if .}}{{if .File}}<span class="code">{{base .File}}:{{.Line}}</span> <strong>{{.Symbol}}</strong>{{else}}<span class="muted">service code only</span>{{end}}<div class="conf">{{.Method}} · confidence {{pct .Confidence}}{{if .Detail}} · {{.Detail}}{{end}}</div>{{else}}<span class="muted">not linked</span>{{end}}{{end}}`

var servicesHTML = statusBar + linkCell + `{{define "services"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Runtime · {{.Product}}</title>{{template "style"}}</head><body data-autorefresh="15"><main class="wide">
{{template "nav" "services"}}
<div class="pagehead"><div><h1>Runtime</h1><div class="sub">Services seen in production through OpenTelemetry, over the last 15 minutes, and how their endpoints link to your code.</div></div></div>
{{template "statusbar" .Status}}
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
<div class="card table">{{if .Services}}<table class="mt">
<tr><th>Service</th><th>Version</th><th class="num">Requests</th><th class="num">Errors</th><th class="num">p95</th><th>Linked to code</th><th>Code index</th><th>PRI</th>{{if .RecsOn}}<th>To fix</th><th>Report</th>{{end}}</tr>
{{range $sv := .Services}}<tr>
<td><div class="cell2"><a class="strong" href="/services/{{.ID}}" title="{{.ServiceKeyString}}">{{.Name}}</a><span class="sub">{{.Env}}{{with .Cluster}} · {{.}}{{end}}{{with .Namespace}} · {{.}}{{end}}{{with .Warnings}} <span class="warnmark" title="{{range $i, $w := .}}{{if $i}} · {{end}}{{$w}}{{end}}">⚠ {{len .}} warning{{if ne (len .) 1}}s{{end}}</span>{{end}}</span></div></td>
<td><div class="cell2"><span class="code clip" title="{{range $i, $v := .Versions}}{{if $i}}, {{end}}{{$v}}{{end}}">{{with .Versions}}{{with index . 0}}{{printf "%.12s" .}}{{else}}(none){{end}}{{else}}(none){{end}}</span><span class="sub">{{.Instances}} instance{{if ne .Instances 1}}s{{end}}{{if gt (len .Versions) 1}} · {{len .Versions}} versions{{end}}</span></div></td>
<td class="num">{{.Requests}}</td><td class="num{{if ge .ErrorRate 0.05}} bad{{end}}">{{pct1 .ErrorRate}}</td><td class="num">{{msf .P95Ms}}</td>
<td class="nowrap{{if and .Endpoints (not .LinkedEndpoints)}} warn{{end}}">{{.LinkedEndpoints}} of {{.Endpoints}}</td>
<td>{{if .Code.Indexed}}<div class="cell2"><span class="code">{{base .Code.Repo}}</span><span class="sub"><span class="code">@{{printf "%.7s" .Code.Commit}}</span> · {{.Code.Match}}</span></div>{{else if .Code.ThirdParty}}<span class="sub" title="{{.Code.Reason}}">{{.Code.ThirdParty}} · third-party software, no index needed</span>{{else}}<span class="sub warn">{{.Code.Reason}}</span>{{end}}</td>
<td>{{template "primini" (pricard $.PRI .ServiceKeyString "service" "/runtime")}}</td>
{{if $.RecsOn}}<td>{{with index $.Fixes .ServiceKeyString}}{{if .All}}<div class="cell2"><a class="strong" href="/services/{{$sv.ID}}#fix">{{.All}} signal{{if ne .All 1}}s{{end}}</a><span class="sub">{{.Change}} with a code change</span></div>{{else}}<span class="muted">none</span>{{end}}{{else}}<span class="muted">none</span>{{end}}</td>
<td><span class="report" data-report="{{$sv.ID}}" data-report-version="{{with index $.Fixes .ServiceKeyString}}{{.Version}}{{end}}"><a class="rbtn" href="/runtime/report?service={{$sv.ID}}" target="_blank" rel="noopener" title="Open the PDF report of {{$sv.ServiceKeyString}}; download it from the viewer"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 3h7l5 5v13H7zM14 3v5h5M10 13h6M10 17h6"/></svg>Report<span class="newtag" title="What to fix changed since you last opened this report">New</span></a></span></td>{{end}}
</tr>{{end}}</table>
{{else}}<span class="muted">No telemetry yet. Point an OpenTelemetry Collector or SDK at this engine's OTLP ports.</span>{{end}}</div>
{{template "pager" .Pager}}
</main></body></html>{{end}}`

var serviceHTML = `{{define "optable"}}{{if .}}<table><tr><th>Operation</th><th class="num">Calls</th><th class="num">Errors</th><th class="num">p50</th><th class="num">p95</th><th class="num">p99</th><th>Status codes</th><th>Code</th></tr>
{{range .}}<tr><td class="code">{{.Name}}{{if .Peer}} → {{.Peer}}{{end}}{{if .System}}<div class="conf">{{.System}}</div>{{end}}</td>
<td class="num">{{.Count}}</td><td class="num">{{pct1 .ErrorRate}}</td><td class="num">{{msf .P50Ms}}</td><td class="num">{{msf .P95Ms}}</td><td class="num">{{msf .P99Ms}}</td>
<td class="code">{{range $k, $v := .Codes}}{{$k}}:{{$v}} {{end}}</td><td>{{template "link" .Link}}</td></tr>{{end}}</table>{{else}}<span class="muted">None in this window.</span>{{end}}{{end}}
{{define "service"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="15"><title>{{.Product}} service</title>{{template "style"}}</head><body><main style="max-width:1100px">
{{template "nav" "services"}}
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}
{{with .D}}{{$s := .Summary}}
<div class="svchead"><div>
<h1>{{$s.ServiceKeyString}}</h1>
<div class="chips"><span class="chip">{{$s.Requests}} requests</span><span class="chip">{{pct1 $s.ErrorRate}} errors</span><span class="chip">p95 {{msf $s.P95Ms}}</span>
<span class="chip">{{$s.Instances}} instance{{if ne $s.Instances 1}}s{{end}}</span>
<span class="chip">{{if $s.Code.Indexed}}code <span class="code">{{$s.Code.Repo}}@{{printf "%.7s" $s.Code.Commit}}</span> ({{$s.Code.Match}}){{else if $s.Code.ThirdParty}}<span title="{{$s.Code.Reason}}">{{$s.Code.ThirdParty}} · third-party software, no index needed</span>{{else}}<span class="warn">{{$s.Code.Reason}}</span>{{end}}</span></div>
{{range $s.Warnings}}<div class="conf warn">{{.}}</div>{{end}}
</div></div>
{{template "pribanner" (pricard $.PRI $s.ServiceKeyString "service" (printf "/services/%d" $s.ID))}}
{{end}}
{{if .RecsOn}}{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{template "autofixdone" .}}{{template "gateblocked" .Gate}}<div class="fixhead"><h2 id="fix">What to fix</h2>{{if .Fixes}}{{template "autofixsvc" .AutoFix}}{{end}}</div>
<p class="muted" style="margin-top:0">Production signals on this service, traced to the code most likely causing them. {{.FixCount}} of {{.FixTotal}} have a fix.</p>
{{if .Fixes}}<div class="rcards">{{range .Fixes}}{{template "rulecard" .}}{{end}}</div>{{else}}<div class="card muted">No signal is firing on this service.</div>{{end}}
{{with .D}}<div class="lockrow">{{template "lockcard" (fixlock (printf "/services/%d" .Summary.ID) "Fixes on this service checked after each deploy")}}</div>{{end}}
{{if .GraphOn}}{{with .D}}<div class="card gconn"><div class="sthead"><h3>Map</h3><span class="muted">What this service serves, what it calls and which code runs it.</span><a href="/graph?focus=svc:{{.Summary.ID}}">Open in Production Context Graph →</a></div><a class="glocked" href="/graph/unlock?back=/services/{{.Summary.ID}}">{{template "lockicon"}} Infrastructure behind this service: pods, nodes, databases and cloud resources · Unlock to get this feature</a></div>{{end}}{{end}}
{{else if .Findings}}<h2>Active findings</h2>{{range .Findings}}{{template "findingcard" .}}{{end}}{{end}}
{{with .D}}
<h2>Endpoints</h2><div class="card table">{{template "optable" .Endpoints}}</div>
<h2>Dependencies it calls</h2><div class="card table">{{template "optable" .Dependencies}}</div>
<h2>Exceptions</h2><div class="card table">{{if .Exceptions}}<table><tr><th>Exception</th><th>Where</th><th class="num">Count</th><th>Code</th></tr>
{{range .Exceptions}}<tr><td class="code">{{.Type}}<div class="conf">{{.Message}}</div></td><td class="code">{{.Operation}}</td><td class="num">{{.Count}}</td><td>{{template "link" .Link}}</td></tr>{{end}}</table>{{else}}<span class="muted">None in this window.</span>{{end}}</div>
<h2>Log messages</h2><div class="card table">{{if .Logs}}<table><tr><th>Level</th><th>Message</th><th class="num">Count</th><th class="num">With trace id</th><th>Code</th></tr>
{{range .Logs}}<tr><td>{{sev .Severity}}</td><td class="code">{{.Template}}</td><td class="num">{{.Count}}</td><td class="num">{{.WithTrace}}</td><td>{{template "link" .Link}}</td></tr>{{end}}</table>{{else}}<span class="muted">None in this window.</span>{{end}}</div>
<h2>Instances</h2><div class="card table"><table><tr><th>Instance</th><th>Version</th><th>Last seen</th></tr>
{{range .Instances}}<tr><td class="code">{{if .Instance}}{{.Instance}}{{else}}(unnamed){{end}}</td><td class="code">{{if .Version}}{{.Version}}{{else}}(none){{end}}</td><td>{{when .LastSeen}}</td></tr>{{end}}</table></div>
{{if .Metrics}}<h2>Metrics</h2><div class="card table"><table><tr><th>Metric</th><th class="num">Last</th><th class="num">Max</th></tr>
{{range .Metrics}}<tr><td class="code">{{.Name}}{{if .Unit}} ({{.Unit}}){{end}}</td><td class="num">{{printf "%.4g" .Last}}</td><td class="num">{{printf "%.4g" .Max}}</td></tr>{{end}}</table></div>{{end}}
<h2>Internal operations</h2><div class="card table">{{template "optable" .Internal}}</div>
{{end}}
<p class="muted">{{template "statusbar" .Status}}</p>
</main></body></html>{{end}}`
