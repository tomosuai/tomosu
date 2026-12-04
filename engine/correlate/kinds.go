// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package correlate

import (
	"regexp"
	"strings"
)

// Dependency kinds shared by code findings and production signals.
const (
	KindHTTP      = "http"
	KindDB        = "db"
	KindCache     = "cache"
	KindGenAI     = "genai"
	KindRPC       = "rpc"
	KindMessaging = "messaging"
)

var calleeKinds = []struct {
	kind string
	re   *regexp.Regexp
}{
	{KindGenAI, regexp.MustCompile(`^(openai|anthropic|google\.genai|google\.generativeai)\.`)},
	{KindCache, regexp.MustCompile(`^(redis|aioredis|pymemcache|memcache)\.`)},
	{KindDB, regexp.MustCompile(`^(sqlite3|psycopg|psycopg2|asyncpg|pymysql|MySQLdb|pymongo|motor|sqlalchemy|django\.db)\.|(^|\.)(execute|executemany|executescript|fetchall|fetchone|cursor)$`)},
	{KindRPC, regexp.MustCompile(`^grpc\.`)},
	{KindMessaging, regexp.MustCompile(`^(kafka|confluent_kafka|aiokafka|pika|aio_pika|kombu|celery|boto3\.client\.sqs)\.`)},
	{KindHTTP, regexp.MustCompile(`^(requests|httpx|aiohttp|urllib|urllib3|http\.client)\.`)},
}

// CalleeKind classifies a resolved callee from code ("" if unknown).
func CalleeKind(callee string) string {
	for _, k := range calleeKinds {
		if k.re.MatchString(callee) {
			return k.kind
		}
	}
	return ""
}

// SystemKind classifies a dependency system recorded from telemetry
// ("http", "db:postgresql", "genai:openai", "rpc:grpc", "messaging:kafka").
func SystemKind(system string) string {
	switch {
	case system == "db:redis" || system == "db:memcached":
		return KindCache
	case strings.HasPrefix(system, "db:"):
		return KindDB
	case strings.HasPrefix(system, "genai:"):
		return KindGenAI
	case strings.HasPrefix(system, "rpc:"):
		return KindRPC
	case strings.HasPrefix(system, "messaging:"):
		return KindMessaging
	case system == "http":
		return KindHTTP
	}
	return ""
}
