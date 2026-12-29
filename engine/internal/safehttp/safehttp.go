// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package safehttp makes outbound HTTP clients safe to point at addresses the
// engine does not control (a model endpoint, a code host, a webhook). It
// decides what a client may do when the server answers with a redirect, so a
// key, a token or source code is never carried to another host.
//
// Two policies:
//
//   - SameHost: for requests whose body carries source code or whose headers
//     carry a model key. A redirect is followed only to the same scheme and
//     host (a trailing-slash redirect, say). Any other redirect is refused
//     with an error and nothing is sent to the new address.
//   - Guard: for code-host, registry, storage and webhook clients, where some
//     redirects are expected (a repository archive served from another host).
//     The redirect is followed, but credential headers are dropped when the
//     host changes, a request body is never re-sent to another host, and
//     https is never downgraded to http.
//
// Go's own client already drops Authorization and Cookie on a redirect to an
// unrelated host, but it copies every other header (x-api-key,
// x-goog-api-key, PRIVATE-TOKEN) and re-sends the body on a 307 or 308. These
// policies close both gaps.
package safehttp

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// maxRedirects matches net/http's default limit.
const maxRedirects = 10

// RedirectError reports a redirect the client refused to follow.
type RedirectError struct {
	From, To string // scheme://host of the original request and of the redirect
	Reason   string
}

func (e *RedirectError) Error() string {
	return fmt.Sprintf("refused a redirect from %s to %s: %s", e.From, e.To, e.Reason)
}

// SameHost returns a copy of c (a new client when c is nil) that follows
// redirects only to the same scheme and host as the original request. The
// copy keeps c's transport, cookie jar and timeout.
func SameHost(c *http.Client) *http.Client {
	return with(c, sameHost)
}

// Guard returns a copy of c (a new client when c is nil) that follows
// redirects safely: credential headers are dropped when the host changes, a
// body is never re-sent to another host, and https is never downgraded.
func Guard(c *http.Client) *http.Client {
	return with(c, guard)
}

func with(c *http.Client, check func(*http.Request, []*http.Request) error) *http.Client {
	var cp http.Client
	if c != nil {
		cp = *c
	}
	cp.CheckRedirect = check
	return &cp
}

func origin(r *http.Request) string {
	return strings.ToLower(r.URL.Scheme) + "://" + strings.ToLower(r.URL.Host)
}

func sameHost(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errors.New("stopped after 10 redirects")
	}
	from, to := origin(via[0]), origin(req)
	if from != to {
		return &RedirectError{From: from, To: to,
			Reason: "requests that carry a key or source code only follow redirects to the same address; set the final address in the configuration instead"}
	}
	return nil
}

func guard(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errors.New("stopped after 10 redirects")
	}
	first := via[0]
	from, to := origin(first), origin(req)
	if strings.EqualFold(first.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return &RedirectError{From: from, To: to, Reason: "it would downgrade https to http"}
	}
	if from == to {
		return nil
	}
	// A 307 or 308 re-sends the original body; never to another host.
	if req.GetBody != nil || req.ContentLength > 0 {
		return &RedirectError{From: from, To: to, Reason: "it would re-send the request body to another host"}
	}
	for name := range req.Header {
		if Sensitive(name) {
			req.Header.Del(name)
		}
	}
	return nil
}

// sensitiveHeaders are credential headers by exact (canonical) name.
var sensitiveHeaders = map[string]bool{
	"Authorization":       true,
	"Proxy-Authorization": true,
	"Cookie":              true,
	"Cookie2":             true,
	"Private-Token":       true, // GitLab
	"Job-Token":           true, // GitLab CI
	"X-Api-Key":           true, // Anthropic
	"X-Goog-Api-Key":      true, // Gemini
	"Api-Key":             true, // Azure OpenAI
	"X-Csrf-Token":        true,
}

// Sensitive reports whether a header may carry a credential: a known name,
// or any name that mentions a token, key, secret, password, session,
// signature or authorization, or an AWS signing header.
func Sensitive(name string) bool {
	if sensitiveHeaders[http.CanonicalHeaderKey(name)] {
		return true
	}
	n := strings.ToLower(name)
	if strings.HasPrefix(n, "x-amz-") {
		return true
	}
	for _, w := range []string{"token", "key", "secret", "password", "session", "signature", "auth", "cookie", "csrf"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}
