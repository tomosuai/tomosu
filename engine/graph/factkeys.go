package graph

// RuntimeFacts lists, per runtime target, the facts a runtime rule may read
// as runtime.<name>. The rules contract (ruletest.Contract) rejects a rule
// that reads anything else, and TestRuntimeFactsAreDeclared keeps this list
// equal to what Subjects really gives.
var RuntimeFacts = map[string][]string{
	TargetEndpoint: {"avg_ms", "base_avg_ms", "base_count", "base_error_rate", "base_errors", "base_max_ms", "base_minutes", "base_p50_ms", "base_p95_ms", "base_p99_ms", "base_rate_per_min", "count", "dns_failures", "err_avg_ms", "error_rate", "errors", "kind", "max_ms", "minutes", "name", "ok_avg_ms", "p50_ms", "p95_ms", "p99_ms", "rate_per_min", "refused", "refused_share", "second_mode_share", "second_mode_slower_x", "share_429", "share_4xx", "share_500", "share_502", "share_503", "share_504", "share_5xx", "slow_share_1000", "slow_share_2000", "slow_share_500", "system", "throttled", "throttled_share", "timeout_share", "timeouts"},
	TargetCall:     {"avg_ms", "base_avg_ms", "base_calls_per_request", "base_count", "base_error_rate", "base_errors", "base_max_ms", "base_minutes", "base_p50_ms", "base_p95_ms", "base_p99_ms", "callee", "callee_kind", "caller", "calls", "calls_per_request", "count", "dns_failures", "err_avg_ms", "error_rate", "errors", "failed_share", "fast_retries", "in_request", "is_cache", "is_db", "is_genai", "max_calls_per_request", "max_ms", "minutes", "ok_avg_ms", "p50_ms", "p95_ms", "p99_ms", "peer", "permanent", "permanent_share", "provider", "refused", "refused_share", "repeat_share", "requests", "retries_after_permanent", "second_mode_share", "second_mode_slower_x", "share_429", "share_4xx", "share_500", "share_502", "share_503", "share_504", "share_5xx", "slow_share_1000", "slow_share_2000", "slow_share_500", "system", "throttled", "throttled_share", "timeout_share", "timeouts"},
	TargetLog:      {"base_count", "base_per_min", "count", "exception_message", "exception_type", "is_error", "is_fatal", "is_warning", "peak_per_min", "per_min", "placeholders", "severity", "template", "trace_share"},
	TargetService:  {"base_error_log_share", "base_error_logs", "base_error_rate", "base_log_rate_per_min", "base_logs", "base_rate_per_min", "base_requests", "base_spans", "error_log_share", "error_logs", "error_rate", "log_rate_per_min", "logs", "name", "rate_per_min", "requests", "spans"},
	TargetMetric:   {"attrs", "avg", "burst_x", "delta_avg", "delta_max", "first", "growth", "instance", "kind", "last", "max", "minutes", "monotonic", "name", "rising_share", "series", "unit"},
}

// RuntimeCodeFacts are the facts a runtime rule may read as code.<name>.
var RuntimeCodeFacts = []string{"service", "env", "cluster", "versions"}
