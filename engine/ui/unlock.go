package ui

// Unlocking a browser with the start-up key, once: the key is typed (or a
// one-time link printed at start is clicked) and the browser stays unlocked
// like a GitHub sign-in, so no form asks for the key again.

import (
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// UnlockTTL is how long a one-time unlock link works.
const UnlockTTL = 15 * time.Minute

type unlockCodes struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func (u *unlockCodes) add(code string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for c, at := range u.m {
		if time.Since(at) > UnlockTTL {
			delete(u.m, c)
		}
	}
	u.m[code] = time.Now()
}

// take uses a code once.
func (u *unlockCodes) take(code string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	at, ok := u.m[code]
	delete(u.m, code)
	return ok && time.Since(at) <= UnlockTTL
}

// NewUnlockCode returns a fresh one-time code.
func NewUnlockCode() string { return NewToken()[:24] }

func (s *server) unlockRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /unlock", s.unlockPage)
	mux.HandleFunc("POST /unlock", s.unlockWithKey)
	mux.HandleFunc("GET /unlock/{code}", s.unlockWithCode)
	mux.HandleFunc("POST /api/unlock-link", s.newUnlockLink)
}

func safeNext(n string) string {
	if !strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") || strings.HasPrefix(n, "/unlock") {
		return "/dashboard"
	}
	return n
}

// startKeySession unlocks this browser.
func (s *server) startKeySession(w http.ResponseWriter, r *http.Request, name, keyID, how string) {
	se := &session{id: ghapp.NewState() + ghapp.NewState(), csrf: ghapp.NewState(), key: true, keyName: name, accessKey: keyID, expires: time.Now().Add(sessionTTL)}
	s.sess.put(se)
	sec := secureCookie(r)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: se.id, Path: "/", MaxAge: int(sessionTTL.Seconds()), HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: sec})
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: se.csrf, Path: "/", MaxAge: int(sessionTTL.Seconds()), SameSite: http.SameSiteStrictMode, Secure: sec})
	s.event("sign-in", sessionActor(se), "browser unlocked "+how)
}

func (s *server) unlockPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = unlockTmpl.ExecuteTemplate(w, "unlock", map[string]any{"Product": brand.DisplayName, "Binary": brand.BinaryName,
		"Next": safeNext(r.URL.Query().Get("next")), "Problem": r.URL.Query().Get("problem"), "GitHub": s.app() != nil, "Unlocked": s.session(r) != nil,
		"Setup": s.setupOpen(r), "KeyOnly": r.URL.Query().Get("key") == "1"})
}

func (s *server) unlockWithKey(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.FormValue("next"))
	name, keyID, ok := s.keyWho(r.FormValue("key"))
	if !ok {
		http.Redirect(w, r, "/unlock?next="+url.QueryEscape(next)+"&problem="+url.QueryEscape("That key is not right. Use the start-up key (printed when the engine starts, or set with "+brand.Env("UI_TOKEN")+") or an access key made in Settings → Access keys or with `"+brand.BinaryName+" keys create`."), http.StatusSeeOther)
		return
	}
	if name == "machine key" {
		name = "start-up key"
	}
	how := "with the start-up key"
	if k, ok := strings.CutPrefix(name, "key: "); ok {
		how = "with access key " + k
	}
	s.startKeySession(w, r, name, keyID, how)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *server) unlockWithCode(w http.ResponseWriter, r *http.Request) {
	if !s.unlock.take(r.PathValue("code")) {
		http.Redirect(w, r, "/unlock?problem="+url.QueryEscape("That unlock link was already used or has expired. Enter the key, or make a new link with `"+brand.BinaryName+" unlock-link`."), http.StatusSeeOther)
		return
	}
	s.startKeySession(w, r, "start-up key", "", "with a one-time link")
	http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
}

// newUnlockLink makes a fresh one-time link (for `unlock-link`).
func (s *server) newUnlockLink(w http.ResponseWriter, r *http.Request) {
	if _, msg, ok := s.allow(r, scopeAdmin, ""); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
		return
	}
	code := NewUnlockCode()
	s.unlock.add(code)
	writeJSON(w, http.StatusOK, map[string]any{"path": "/unlock/" + code, "expires_in_minutes": int(UnlockTTL.Minutes())})
}

var unlockTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`{{define "unlock"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Unlock · {{.Product}}</title>{{template "style"}}</head><body><main style="max-width:520px">
{{template "nav" ""}}
<h1>Make changes</h1>
<div class="muted">Anyone who can open the console can look around. To accept, reject or change anything, unlock this browser once; it stays unlocked for 12 hours or until you sign out.</div>
{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{if and .Unlocked (not .KeyOnly)}}<div class="banner good">This browser can already make changes. <a href="{{.Next}}">Continue</a></div>{{end}}
{{if .Setup}}<div class="card" style="margin:16px 0;border-color:var(--accent)"><h2 style="margin-top:0">Set up {{.Product}}</h2><div class="muted">Nobody can sign in yet. You are on the computer that runs the engine, so you can start without a key: the next step connects GitHub so your team can sign in with it.</div>
<form method="post" action="/setup" style="margin-top:12px"><input type="hidden" name="next" value="{{.Next}}"><button type="submit">Start setup</button></form></div>{{end}}
{{if and .GitHub (not .KeyOnly)}}<div class="card" style="margin:16px 0"><a class="btn" href="/auth/github/login?next={{.Next}}">Sign in with GitHub</a><div class="muted" style="margin-top:8px">Recommended: your changes are recorded under your name, and fix pull requests open as you.</div></div>{{end}}
<div class="card" style="margin:16px 0"><form method="post" action="/unlock"><input type="hidden" name="next" value="{{.Next}}">
<label>{{if or .GitHub .Setup}}Or use {{end}}a key<input type="password" name="key" autocomplete="current-password" required autofocus></label>
<button type="submit">Unlock this browser</button></form>
<div class="muted" style="margin-top:8px">The start-up key or an access key (Settings → Access keys, or <span class="code">{{.Binary}} keys create</span>). The engine also prints a one-click link at start that unlocks without typing; <span class="code">{{.Binary}} unlock-link</span> prints a new one.</div></div>
</main></body></html>{{end}}`))
