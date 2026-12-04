// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package redact turns raw runtime text into templates that keep the shape
// of a message and drop its values (evidence is redacted by
// default; templates, not raw log lines).
//
// Template("charge failed for jane@x.com order 8812 (id=3f9a…)") gives
// "charge failed for <email> order <num> (id=<hex>)".
package redact

import (
	"regexp"
	"strings"
)

// MaxLen caps any template.
const MaxLen = 300

var rules = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)\b(bearer|basic|token|apikey|api_key|api-key|password|passwd|secret|authorization)\b(\s*[:=]\s*|\s+)("[^"]*"|'[^']*'|\S+)`), "$1$2<secret>"},
	{regexp.MustCompile(`\b(eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})\b`), "<jwt>"},
	{regexp.MustCompile(`(?i)\b[A-Z0-9._%+-]+@[A-Z0-9.-]+\.[A-Z]{2,}\b`), "<email>"},
	{regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`), "<url>"},
	{regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`), "<uuid>"},
	{regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b`), "<ip>"},
	{regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,4}:){3,7}[0-9a-f]{1,4}\b`), "<ip>"},
	{regexp.MustCompile(`(?i)\b(?:0x)?[0-9a-f]*[a-f][0-9a-f]*[0-9][0-9a-f]*\b|\b(?:0x)?[0-9a-f]*[0-9][0-9a-f]*[a-f][0-9a-f]*\b`), "<hex>"},
	{regexp.MustCompile(`"[^"\n]{0,200}"`), "<str>"},
	{regexp.MustCompile(`'[^'\n]{0,200}'`), "<str>"},
	{regexp.MustCompile(`[-+]?\b\d+(?:[.,]\d+)*\b`), "<num>"},
}

var spaces = regexp.MustCompile(`\s+`)

// Template redacts values from free text such as a log message or an
// exception message.
func Template(s string) string {
	if len(s) > 4*MaxLen {
		s = s[:4*MaxLen]
	}
	for _, r := range rules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	return truncate(s, MaxLen)
}

var (
	sqlString = regexp.MustCompile(`'(?:[^']|'')*'`)
	sqlNumber = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
	sqlList   = regexp.MustCompile(`\(\s*\?(?:\s*,\s*\?)*\s*\)`)
)

// SQL normalizes a statement: literals become ?, value lists (?, ?, ?) collapse.
func SQL(s string) string {
	s = sqlString.ReplaceAllString(s, "?")
	s = sqlNumber.ReplaceAllString(s, "?")
	s = sqlList.ReplaceAllString(s, "(?)")
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	return truncate(s, MaxLen)
}

// URL keeps scheme, host and path and drops query, fragment and userinfo.
func URL(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if i := strings.Index(u, "://"); i >= 0 {
		rest := u[i+3:]
		if at := strings.Index(rest, "@"); at >= 0 && (strings.Index(rest, "/") < 0 || at < strings.Index(rest, "/")) {
			u = u[:i+3] + rest[at+1:]
		}
	}
	return truncate(u, MaxLen)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}
