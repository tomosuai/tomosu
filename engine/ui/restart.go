// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Restarting the engine from the console. Model settings and a few others
// are read when the engine starts, so saving them needs a restart. Until
// then every page shows a bar saying so, and admins can restart from it:
// the engine shuts down cleanly and starts again in place (sessions are
// kept on disk, so nobody is signed out).

import (
	"net/http"
	"sync/atomic"
	"time"
)

// pendingRestart is set when a saved change takes effect only after a
// restart. A restart starts a new process, which clears it.
type pendingRestart struct{ needed atomic.Bool }

func (s *server) restartRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/engine/restart", s.restartEngine)
}

func (s *server) restartEngine(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Restart == nil {
		redirectOr(w, r, "/settings", http.StatusNotFound, "This engine cannot be restarted from the console; restart it where it runs.", nil)
		return
	}
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		redirectOr(w, r, "/settings", http.StatusUnauthorized, msg, nil)
		return
	}
	s.event("engine", actor, "restarted the engine from the console")
	if wantsHTML(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = pageTmpl.ExecuteTemplate(w, "restarting", map[string]any{"Back": safeNext(firstOr(r.FormValue("back"), "/settings"))})
	} else {
		writeJSON(w, http.StatusAccepted, map[string]any{"restarting": true})
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	// Answer first, then go: the page polls until the engine is back.
	go func() {
		time.Sleep(300 * time.Millisecond)
		s.cfg.Restart()
	}()
}

const restartingHTML = `{{define "restarting"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Restarting</title>{{template "style"}}</head><body><main>
{{template "nav" "settings"}}<div class="pagehead"><div><h1>Restarting the engine</h1><div class="sub">It shuts down cleanly and starts again with the saved settings. You stay signed in.</div></div></div>
<div class="card" data-restart-wait="{{.Back}}"><span class="busy">Restarting…</span> <span class="muted">This page goes back by itself once the engine answers again (usually a few seconds).</span></div>
</main></body></html>{{end}}`
