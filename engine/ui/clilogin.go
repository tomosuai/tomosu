// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Terminal sign-in. `login github|gitlab|bitbucket --engine URL` gives the
// terminal a console session of its own, so every console action has a
// command that acts as the person: pull and merge requests opened as them,
// scans of the branches they can read.
//
// It works like a device sign-in. The terminal asks for a code; the person
// opens this engine's page in a browser, checks that the code matches the
// one in their terminal, and signs in with the host as usual. That sign-in
// makes a new session with its own token (never the browser's, so the two
// never refresh each other's token away); the browser keeps whatever session
// it had, and the new session is handed to the terminal once.

import (
	"crypto/rand"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

const (
	cliLoginTTL = 10 * time.Minute
	cliLoginMax = 50
	// cliLoginDonePath is where a sign-in started for a terminal comes back
	// to; the callbacks recognise it and hand the session to the terminal.
	cliLoginDonePath = "/cli/login/done"
	// Letters that cannot be mistaken for one another when read aloud or typed.
	cliCodeLetters = "BCDFGHJKLMNPQRSTVWXZ"
)

type cliLogin struct {
	device, user, host string
	created            time.Time
	// session is the session made for the terminal, once the person signed in.
	session string
}

type cliLogins struct {
	mu sync.Mutex
	m  map[string]*cliLogin // by user code
}

func (c *cliLogins) sweepLocked(now time.Time) {
	for k, l := range c.m {
		if now.Sub(l.created) > cliLoginTTL {
			delete(c.m, k)
		}
	}
}

func cliUserCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	out := make([]byte, 0, 9)
	for i, v := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, cliCodeLetters[int(v)%len(cliCodeLetters)])
	}
	return string(out)
}

func (c *cliLogins) start(host string) (*cliLogin, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.sweepLocked(now)
	if len(c.m) >= cliLoginMax {
		return nil, false
	}
	l := &cliLogin{device: ghapp.NewState() + ghapp.NewState(), user: cliUserCode(), host: host, created: now}
	for c.m[l.user] != nil {
		l.user = cliUserCode()
	}
	c.m[l.user] = l
	return l, true
}

// get returns a live sign-in by its user code.
func (c *cliLogins) get(user string) *cliLogin {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(time.Now())
	if l := c.m[strings.ToUpper(strings.TrimSpace(user))]; l != nil {
		cp := *l
		return &cp
	}
	return nil
}

// finish records the session made for a waiting terminal. It reports false
// when the code is unknown, expired, already used or for another host.
func (c *cliLogins) finish(user, host, session string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(time.Now())
	l := c.m[strings.ToUpper(user)]
	if l == nil || l.session != "" || l.host != host {
		return false
	}
	l.session = session
	return true
}

// take answers the terminal's poll: the finished sign-in (removed, so its
// session is handed out once), a pending one, or nil when there is none.
func (c *cliLogins) take(device string) (l *cliLogin, pending bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(time.Now())
	for k, x := range c.m {
		if device == "" || x.device != device {
			continue
		}
		if x.session == "" {
			return nil, true
		}
		delete(c.m, k)
		cp := *x
		return &cp, false
	}
	return nil, false
}

func (s *server) cliLoginRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/cli/login/start", s.cliLoginStart)
	mux.HandleFunc("POST /api/cli/login/poll", s.cliLoginPoll)
	mux.HandleFunc("GET /cli/login", s.cliLoginPage)
	mux.HandleFunc("GET "+cliLoginDonePath, s.cliLoginDone)
}

func cliHostTitle(host string) string {
	if host == "github" {
		return "GitHub"
	}
	return forge.Title(host)
}

func (s *server) cliLoginStart(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(strings.TrimSpace(r.FormValue("host")))
	switch host {
	case "github":
		if s.app() == nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "GitHub is not connected to this engine: an admin connects it on the Connect page, or with `" + brand.BinaryName + " connect github`"})
			return
		}
	case "gitlab", "bitbucket":
		if s.forgeApp(host) == nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": forge.Title(host) + " is not connected to this engine: an admin connects it on the Connect page, or with `" + brand.BinaryName + " connect " + host + "`"})
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "host must be github, gitlab or bitbucket"})
		return
	}
	l, ok := s.cli.start(host)
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many sign-ins are waiting; try again in a few minutes"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code": l.device, "user_code": l.user, "host": host,
		"verify_url": baseURL(r) + "/cli/login?code=" + url.QueryEscape(l.user),
		"expires_in": int(cliLoginTTL / time.Second), "interval": 2,
	})
}

func (s *server) cliLoginPoll(w http.ResponseWriter, r *http.Request) {
	l, pending := s.cli.take(r.FormValue("device_code"))
	switch {
	case pending:
		writeJSON(w, http.StatusOK, map[string]string{"status": "pending"})
		return
	case l == nil:
		writeJSON(w, http.StatusGone, map[string]string{"error": "this sign-in expired or was already used; start again"})
		return
	}
	se := s.sess.get(l.session)
	if se == nil {
		writeJSON(w, http.StatusGone, map[string]string{"error": "the session ended before the terminal picked it up; start again"})
		return
	}
	se.mu.Lock()
	expires := se.expires
	se.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"status": "done", "session": se.id, "csrf": se.csrf, "host": l.host,
		"login": se.user.Login, "expires": expires.UTC().Format(time.RFC3339)})
}

// cliLoginCode reports whether a sign-in's return address is a terminal's
// page, and which code it carries.
func cliLoginCode(next string) (string, bool) {
	u, err := url.Parse(next)
	if err != nil || u.Path != cliLoginDonePath {
		return "", false
	}
	code := strings.TrimSpace(u.Query().Get("code"))
	return code, code != ""
}

// cliLoginFinish hands a new sign-in's session to the terminal waiting on
// code, and shows the browser where to go next.
func (s *server) cliLoginFinish(w http.ResponseWriter, r *http.Request, code string, se *session) {
	if !s.cli.finish(code, firstOr(se.host, "github"), se.id) {
		s.sess.drop(se.id)
	}
	http.Redirect(w, r, cliLoginDonePath+"?code="+url.QueryEscape(code), http.StatusSeeOther)
}

func (s *server) cliLoginPage(w http.ResponseWriter, r *http.Request) {
	code := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("code")))
	l := s.cli.get(code)
	data := map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName, "Code": code}
	if l != nil && l.session == "" {
		next := cliLoginDonePath + "?code=" + url.QueryEscape(l.user)
		start := "/auth/github/login?next=" + url.QueryEscape(next)
		if l.host != "github" {
			start = "/auth/" + l.host + "/login?next=" + url.QueryEscape(next)
		}
		data["Host"], data["Start"] = cliHostTitle(l.host), start
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = cliLoginTmpl.ExecuteTemplate(w, "clilogin", data)
}

func (s *server) cliLoginDone(w http.ResponseWriter, r *http.Request) {
	l := s.cli.get(r.URL.Query().Get("code"))
	data := map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName, "Done": l != nil && l.session != ""}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = cliLoginTmpl.ExecuteTemplate(w, "clilogindone", data)
}

var cliLoginTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`{{define "clilogin"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sign in a terminal · {{.Product}}</title>{{template "style"}}</head><body><main>
<div class="pagehead"><div><h1>Sign in a terminal</h1><div class="sub">A terminal asked to act as you on this engine.</div></div></div>
{{if .Host}}<div class="card">
<p>Check that your terminal shows this code:</p>
<p style="font-size:28px;font-weight:700;letter-spacing:3px;font-family:ui-monospace,monospace">{{.Code}}</p>
<p class="muted">Continue only if you started <code>{{.Binary}} login</code> yourself, just now. The terminal gets its own sign-in with {{.Host}}; this browser stays as it is.</p>
<p><a class="btn" href="{{.Start}}">Continue with {{.Host}}</a></p>
</div>{{else}}<div class="banner">This code is unknown, expired or already used. Run <code>{{.Binary}} login</code> again in your terminal.</div>{{end}}
</main></body></html>{{end}}
{{define "clilogindone"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Terminal sign-in · {{.Product}}</title>{{template "style"}}</head><body><main>
{{if .Done}}<div class="pagehead"><div><h1>Your terminal is signed in</h1><div class="sub">Go back to it; it continues by itself. You can close this tab.</div></div></div>
{{else}}<div class="pagehead"><div><h1>This sign-in did not finish</h1><div class="sub">The code expired or was already used. Run <code>{{.Binary}} login</code> again in your terminal.</div></div></div>{{end}}
</main></body></html>{{end}}`))

// wantsJSON says a terminal or script asked for a JSON answer.
func wantsJSON(r *http.Request) bool {
	return r.FormValue("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json")
}

// jsonAnswers lets a command call a console action that answers a browser
// with a redirect: asked for JSON, it gets the redirect's message instead
// ({"message": …}, or {"error": …} with 409 for a problem). Browsers are
// answered as before.
func jsonAnswers(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !wantsJSON(r) {
			h(w, r)
			return
		}
		rec := &answerRecorder{header: http.Header{}}
		h(rec, r)
		if loc := rec.header.Get("Location"); rec.code/100 == 3 && loc != "" {
			q := url.Values{}
			if u, err := url.Parse(loc); err == nil {
				q = u.Query()
			}
			if p := q.Get("problem"); p != "" {
				writeJSON(w, http.StatusConflict, map[string]string{"error": p})
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"message": q.Get("done")})
			return
		}
		for k, v := range rec.header {
			w.Header()[k] = v
		}
		if rec.code == 0 {
			rec.code = http.StatusOK
		}
		w.WriteHeader(rec.code)
		_, _ = w.Write(rec.body)
	}
}

type answerRecorder struct {
	header http.Header
	code   int
	body   []byte
}

func (a *answerRecorder) Header() http.Header { return a.header }
func (a *answerRecorder) WriteHeader(code int) {
	if a.code == 0 {
		a.code = code
	}
}
func (a *answerRecorder) Write(b []byte) (int, error) {
	if a.code == 0 {
		a.code = http.StatusOK
	}
	a.body = append(a.body, b...)
	return len(b), nil
}
