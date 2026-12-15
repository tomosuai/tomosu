// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

// RuntimeFacts lists, per runtime target, the facts a runtime rule may read
// as runtime.<name>. The rules contract (ruletest.Contract) rejects a rule
// that reads anything else, and TestRuntimeFactsAreDeclared keeps this list
// equal to what Subjects really gives.
var RuntimeFacts = map[string][]string{
	TargetEndpoint: {"avg_ms", "base_avg_ms", "base_count", "base_db_codes", "base_db_shares", "base_error_rate", "base_error_type_shares", "base_error_types", "base_errors", "base_grpc_counts", "base_grpc_shares", "base_max_ms", "base_minutes", "base_p50_ms", "base_p95_ms", "base_p99_ms", "base_rate_per_min", "base_status_counts", "base_status_shares", "best_version_error_rate", "count", "db_codes", "db_shares", "dns_failures", "err_avg_ms", "error_instances", "error_rate", "error_type_shares", "error_types", "errors", "grpc_counts", "grpc_shares", "kind", "max_ms", "minutes", "name", "new_error_types", "new_version", "new_version_avg_ms", "new_version_count", "new_version_error_rate", "ok_avg_ms", "old_version_avg_ms", "old_version_error_rate", "p50_ms", "p95_ms", "p99_ms", "rate_per_min", "refused", "refused_share", "second_mode_share", "second_mode_slower_x", "service_instances", "share_429", "share_4xx", "share_500", "share_502", "share_503", "share_504", "share_5xx", "slow_share_1000", "slow_share_2000", "slow_share_500", "status_counts", "status_shares", "system", "throttled", "throttled_share", "timeout_share", "timeouts", "top_instance_error_share", "version_error_rates", "versions_seen", "worst_version", "worst_version_error_rate"},
	TargetCall:     {"avg_ms", "base_avg_ms", "base_calls_per_request", "base_count", "base_db_codes", "base_db_shares", "base_error_rate", "base_error_type_shares", "base_error_types", "base_errors", "base_grpc_counts", "base_grpc_shares", "base_max_ms", "base_minutes", "base_p50_ms", "base_p95_ms", "base_p99_ms", "base_status_counts", "base_status_shares", "callee", "callee_kind", "caller", "calls", "calls_per_request", "count", "db_codes", "db_shares", "dns_failures", "err_avg_ms", "error_rate", "error_type_shares", "error_types", "errors", "failed_share", "fast_retries", "grpc_counts", "grpc_shares", "in_request", "is_cache", "is_db", "is_genai", "max_calls_per_request", "max_ms", "minutes", "ok_avg_ms", "p50_ms", "p95_ms", "p99_ms", "peer", "permanent", "permanent_share", "provider", "refused", "refused_share", "repeat_share", "requests", "retries_after_permanent", "second_mode_share", "second_mode_slower_x", "share_429", "share_4xx", "share_500", "share_502", "share_503", "share_504", "share_5xx", "slow_share_1000", "slow_share_2000", "slow_share_500", "status_counts", "status_shares", "system", "throttled", "throttled_share", "timeout_share", "timeouts"},
	TargetLog:      {"base_count", "base_per_min", "count", "exception_message", "exception_type", "is_error", "is_fatal", "is_warning", "new_version", "new_version_count", "old_version_count", "peak_per_min", "per_min", "placeholders", "severity", "template", "trace_share"},
	TargetService:  {"base_error_log_share", "base_error_logs", "base_error_rate", "base_log_rate_per_min", "base_logs", "base_rate_per_min", "base_requests", "base_spans", "error_log_share", "error_logs", "error_rate", "log_rate_per_min", "logs", "name", "rate_per_min", "requests", "spans"},
	TargetMetric:   {"attrs", "avg", "burst_x", "delta_avg", "delta_max", "first", "growth", "instance", "kind", "last", "max", "minutes", "monotonic", "name", "rising_share", "series", "unit"},
}

// RuntimeCodeFacts are the facts a runtime rule may read as code.<name>.
var RuntimeCodeFacts = []string{"service", "env", "cluster", "versions"}
