// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"regexp"
	"strings"
)

// ServiceProfile tells AnnotateService how one language names its web
// frameworks, tracing, rate limiting, shutdown handling and server start-up.
// Module patterns match imported modules (with `::` read as `.`); call
// patterns match call-site callees.
type ServiceProfile struct {
	Frameworks []NamedPattern
	Servers    map[string]bool // framework names that serve requests
	Tracing    *regexp.Regexp  // modules
	RateLimit  *regexp.Regexp  // modules
	RateCall   *regexp.Regexp  // callees
	Shutdown   *regexp.Regexp  // callees
	Listen     *regexp.Regexp  // callees
}

// NamedPattern names a module pattern.
type NamedPattern struct {
	Re   *regexp.Regexp
	Name string
}

// AnnotateService adds the service facts JavaScript already reports —
// framework, is_server, has_tracing, has_rate_limit, has_shutdown_handler,
// listens, route_count — to a file of another language. A fact the
// language indexer already set is left alone. It also fills the call-site
// context facts every language should carry (function, in_function,
// in_route, in_async) where a language did not set them.
func AnnotateService(f *File, p ServiceProfile) {
	if f.Facts == nil {
		f.Facts = map[string]any{}
	}
	var mods []string
	for _, m := range asStrings(f.Facts["imports"]) {
		mods = append(mods, strings.ReplaceAll(m, "::", "."))
	}
	anyMod := func(re *regexp.Regexp) bool {
		if re == nil {
			return false
		}
		for _, m := range mods {
			if re.MatchString(m) {
				return true
			}
		}
		return false
	}
	anyCall := func(re *regexp.Regexp) bool {
		if re == nil {
			return false
		}
		for _, s := range f.Sites {
			if s.Kind == SiteCall && re.MatchString(normCallee(str(s.Facts["callee"]))) {
				return true
			}
		}
		return false
	}
	name := ""
	for _, fw := range p.Frameworks {
		if anyMod(fw.Re) {
			name = fw.Name
			break
		}
	}
	routes := int64(0)
	for _, s := range f.Sites {
		if s.Kind == SiteFunction {
			if r, ok := s.Facts["route"].(map[string]any); ok && r != nil {
				routes++
			}
		}
	}
	set := func(k string, v any) {
		if _, ok := f.Facts[k]; !ok {
			f.Facts[k] = v
		}
	}
	set("framework", name)
	set("is_server", p.Servers[name] || routes > 0)
	set("has_tracing", anyMod(p.Tracing))
	set("has_rate_limit", anyMod(p.RateLimit) || anyCall(p.RateCall))
	set("has_shutdown_handler", anyCall(p.Shutdown))
	// Listen names (run, serve, Start) are generic: they count only in a file
	// that imports a web or RPC framework.
	set("listens", name != "" && name != "worker" && anyCall(p.Listen))
	set("route_count", routes)
	FillCallContext(f)
}

// FillCallContext sets function, in_function, in_route and in_async on call
// sites that lack them, from the enclosing function site (the innermost
// function whose lines contain the call).
func FillCallContext(f *File) {
	var fns []*Site
	for i := range f.Sites {
		if f.Sites[i].Kind == SiteFunction {
			fns = append(fns, &f.Sites[i])
		}
	}
	enclosing := func(line int) *Site {
		var best *Site
		for _, fn := range fns {
			if line >= fn.Line && line <= fn.EndLine && (best == nil || fn.Line >= best.Line) {
				best = fn
			}
		}
		return best
	}
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind == SiteFunction {
			continue
		}
		fn := enclosing(s.Line)
		set := func(k string, v any) {
			if _, ok := s.Facts[k]; !ok {
				s.Facts[k] = v
			}
		}
		if fn == nil {
			set("function", "")
			set("in_function", false)
			set("in_route", false)
			set("in_async", false)
			continue
		}
		r, _ := fn.Facts["route"].(map[string]any)
		async, _ := fn.Facts["async"].(bool)
		set("function", fn.Facts["name"])
		set("in_function", true)
		set("in_route", r != nil)
		set("in_async", async)
	}
}

// MarkRoutes marks the function sites named in handlers as request handlers
// (route: {method, path}), for languages where a handler is registered by
// name: http.HandleFunc("/p", h), .route("/p", get(h)). A function that
// already has a route keeps it.
func MarkRoutes(f *File, handlers map[string]map[string]any) {
	if len(handlers) == 0 {
		return
	}
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind != SiteFunction {
			continue
		}
		if r, ok := s.Facts["route"].(map[string]any); ok && r != nil {
			continue
		}
		name := str(s.Facts["name"])
		if r, ok := handlers[name]; ok {
			s.Facts["route"] = r
		} else if r, ok := handlers[str(s.Facts["qualname"])]; ok {
			s.Facts["route"] = r
		}
	}
}

// Language profiles for AnnotateService.
var (
	PythonService = ServiceProfile{
		Frameworks: []NamedPattern{
			{regexp.MustCompile(`^fastapi(\.|$)`), "fastapi"},
			{regexp.MustCompile(`^flask(\.|$)`), "flask"},
			{regexp.MustCompile(`^django(\.|$)`), "django"},
			{regexp.MustCompile(`^starlette(\.|$)`), "starlette"},
			{regexp.MustCompile(`^litestar(\.|$)`), "litestar"},
			{regexp.MustCompile(`^aiohttp\.web`), "aiohttp"},
			{regexp.MustCompile(`^(sanic|tornado|falcon|quart|bottle|pyramid)(\.|$)`), "other"},
			{regexp.MustCompile(`^(grpc|grpcio)(\.|$)`), "grpc"},
			{regexp.MustCompile(`^(celery|dramatiq|rq|arq)(\.|$)`), "worker"},
		},
		Servers:   map[string]bool{"fastapi": true, "flask": true, "django": true, "starlette": true, "litestar": true, "aiohttp": true, "other": true, "grpc": true},
		Tracing:   regexp.MustCompile(`(?i)^(opentelemetry|ddtrace|sentry_sdk|newrelic|elasticapm|langfuse|langsmith|traceloop|logfire|honeycomb)`),
		RateLimit: regexp.MustCompile(`(?i)^(slowapi|flask_limiter|fastapi_limiter|limits|ratelimit|aiolimiter|pyrate_limiter|throttled)`),
		RateCall:  regexp.MustCompile(`(?i)(^|[./])(limit|rate_?limit|limiter|throttle)$`),
		Shutdown:  regexp.MustCompile(`(^|[./])(signal\.signal|add_signal_handler|atexit\.register|on_shutdown|on_event)$`),
		Listen:    regexp.MustCompile(`(^|[./])(uvicorn\.run|run_app|serve_forever|app\.run|run_simple|serve|add_insecure_port|add_secure_port)$`),
	}
	GoService = ServiceProfile{
		Frameworks: []NamedPattern{
			{regexp.MustCompile(`^github\.com/gin-gonic/gin`), "gin"},
			{regexp.MustCompile(`^github\.com/labstack/echo`), "echo"},
			{regexp.MustCompile(`^github\.com/gofiber/fiber`), "fiber"},
			{regexp.MustCompile(`^github\.com/go-chi/chi`), "chi"},
			{regexp.MustCompile(`^github\.com/gorilla/mux`), "gorilla"},
			{regexp.MustCompile(`^google\.golang\.org/grpc$`), "grpc"},
			{regexp.MustCompile(`^net/http$`), "net/http"},
		},
		Servers:   map[string]bool{"gin": true, "echo": true, "fiber": true, "chi": true, "gorilla": true, "grpc": true},
		Tracing:   regexp.MustCompile(`^(go\.opentelemetry\.io/|gopkg\.in/DataDog/dd-trace-go|github\.com/DataDog/dd-trace-go|github\.com/getsentry/sentry-go|github\.com/newrelic/|go\.elastic\.co/apm)`),
		RateLimit: regexp.MustCompile(`^(golang\.org/x/time/rate|go\.uber\.org/ratelimit|github\.com/ulule/limiter|github\.com/didip/tollbooth|github\.com/sethvargo/go-limiter|github\.com/juju/ratelimit|github\.com/throttled/)`),
		RateCall:  regexp.MustCompile(`(?i)(^|[./])(NewLimiter|RateLimit\w*|Throttle\w*)$`),
		Shutdown:  regexp.MustCompile(`(^|[./])(signal\.Notify|signal\.NotifyContext|Shutdown|GracefulStop|RegisterOnShutdown)$`),
		Listen:    regexp.MustCompile(`(^|[./])(ListenAndServe|ListenAndServeTLS|Serve|ServeTLS|Listen|ListenTLS|Run|RunTLS|Start|StartTLS)$`),
	}
	RustService = ServiceProfile{
		Frameworks: []NamedPattern{
			{regexp.MustCompile(`^axum(\.|$)`), "axum"},
			{regexp.MustCompile(`^actix_web(\.|$)`), "actix"},
			{regexp.MustCompile(`^rocket(\.|$)`), "rocket"},
			{regexp.MustCompile(`^warp(\.|$)`), "warp"},
			{regexp.MustCompile(`^poem(\.|$)`), "poem"},
			{regexp.MustCompile(`^tonic(\.|$)`), "tonic"},
			{regexp.MustCompile(`^hyper(\.|$)`), "hyper"},
		},
		Servers:   map[string]bool{"axum": true, "actix": true, "rocket": true, "warp": true, "poem": true, "tonic": true, "hyper": true},
		Tracing:   regexp.MustCompile(`^(opentelemetry|tracing_opentelemetry|opentelemetry_otlp|sentry|datadog|init_tracing_opentelemetry)`),
		RateLimit: regexp.MustCompile(`^(governor|tower_governor|ratelimit|leaky_bucket|tower\.limit|actix_governor)`),
		RateCall:  regexp.MustCompile(`(^|[./])(RateLimitLayer|ConcurrencyLimitLayer|GovernorLayer|rate_limit|concurrency_limit)$`),
		Shutdown:  regexp.MustCompile(`(^|[./])(ctrl_c|with_graceful_shutdown|graceful_shutdown|shutdown_timeout|signal|Signals\.new)$`),
		Listen:    regexp.MustCompile(`(^|[./])(serve|bind|run|launch|bind_rustls|bind_openssl)$`),
	}
)
