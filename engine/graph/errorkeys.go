// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"strings"

	"github.com/tomosuai/tomosu/engine/telemetry"
)

// Error breakdowns (the runtime side of error-code rules). Each operation
// minute and call edge keeps counts per error kind alongside its HTTP status
// counts, under these keys:
//
//	db:<code>    db.response.status_code (SQLSTATE for PostgreSQL, a Redis
//	             error prefix, ...)
//	type:<name>  error.type, or an exception's type, last name part only
//
// gRPC codes are kept as grpc:<number> (as before) and named when facts are
// built. Keys are capped per row (maxCodeKeys) so a service that invents a
// new error type per request cannot grow a row without limit.

const maxCodeKeys = 64

var grpcNames = map[string]string{
	"1": "CANCELLED", "2": "UNKNOWN", "3": "INVALID_ARGUMENT", "4": "DEADLINE_EXCEEDED", "5": "NOT_FOUND",
	"6": "ALREADY_EXISTS", "7": "PERMISSION_DENIED", "8": "RESOURCE_EXHAUSTED", "9": "FAILED_PRECONDITION",
	"10": "ABORTED", "11": "OUT_OF_RANGE", "12": "UNIMPLEMENTED", "13": "INTERNAL", "14": "UNAVAILABLE",
	"15": "DATA_LOSS", "16": "UNAUTHENTICATED",
}

// errorKeys are the db: and type: keys of a span.
func errorKeys(s *telemetry.Span) []string {
	var out []string
	if c := cleanKey(s.Attr("db.response.status_code"), 12); c != "" {
		out = append(out, "db:"+c)
	} else if c := redisReply(s); c != "" {
		out = append(out, "db:"+c)
	}
	isErr := s.Error || len(s.Exceptions) > 0
	seen := map[string]bool{}
	addType := func(t string) {
		if i := strings.LastIndexAny(t, ".:"); i >= 0 {
			t = t[i+1:]
		}
		if t = cleanKey(t, 64); t != "" && !seen[t] && !isNumber(t) {
			seen[t] = true
			out = append(out, "type:"+t)
		}
	}
	if t := s.Attr("error.type"); t != "" && (isErr || t != "_OTHER") {
		addType(t)
	}
	for _, e := range s.Exceptions {
		addType(e.Type)
	}
	return out
}

// redisReplies are the error replies Redis starts its message with. Client
// instrumentations often record only a generic error type (ResponseError),
// so the reply prefix of the status or exception message is the code.
var redisReplies = map[string]bool{"MOVED": true, "ASK": true, "CROSSSLOT": true, "TRYAGAIN": true, "CLUSTERDOWN": true,
	"OOM": true, "EXECABORT": true, "LOADING": true, "READONLY": true, "BUSY": true, "NOSCRIPT": true, "WRONGTYPE": true, "NOAUTH": true}

func redisReply(s *telemetry.Span) string {
	if s.Attr("db.system.name", "db.system") != "redis" {
		return ""
	}
	msgs := []string{s.StatusMsg}
	for _, e := range s.Exceptions {
		msgs = append(msgs, e.Message)
	}
	for _, m := range msgs {
		first, _, _ := strings.Cut(strings.TrimSpace(m), " ")
		if redisReplies[first] {
			return first
		}
	}
	return ""
}

// addKey counts k in codes unless the row is full of other keys.
func addKey(codes map[string]int64, k string, n int64) {
	if _, ok := codes[k]; ok || len(codes) < maxCodeKeys {
		codes[k] += n
	}
}

func cleanKey(s string, max int) string {
	if s == "" || len(s) > max {
		return ""
	}
	for _, r := range s {
		if !(r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return ""
		}
	}
	return s
}

func isNumber(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// breakdown turns a row's code counts into facts: counts and shares of each
// HTTP status, gRPC code (by name), database code and error type.
func breakdown(prefix string, codes map[string]int64, count int64) map[string]any {
	status, grpc, db, types := map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}
	sStatus, sGRPC, sDB, sTypes := map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}
	for k, n := range codes {
		switch {
		case len(k) == 3 && isNumber(k):
			status[k], sStatus[k] = n, ratio(float64(n), float64(count))
		case strings.HasPrefix(k, "grpc:"):
			name := grpcNames[k[5:]]
			if name == "" {
				name = k[5:]
			}
			grpc[name], sGRPC[name] = n, ratio(float64(n), float64(count))
		case strings.HasPrefix(k, "db:"):
			db[k[3:]], sDB[k[3:]] = n, ratio(float64(n), float64(count))
		case strings.HasPrefix(k, "type:"):
			types[k[5:]], sTypes[k[5:]] = n, ratio(float64(n), float64(count))
		}
	}
	return map[string]any{
		prefix + "status_counts": status, prefix + "status_shares": sStatus,
		prefix + "grpc_counts": grpc, prefix + "grpc_shares": sGRPC,
		prefix + "db_codes": db, prefix + "db_shares": sDB,
		prefix + "error_types": types, prefix + "error_type_shares": sTypes,
	}
}
