// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Asking Tomosu Agent about one finding now, whatever its schedule, and the
// agent's schedule and daily budget for the CLI (`agent status`).

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
)

// agentAsker is a Recs that can ask the agent about one finding now (the
// engine's book). Other Recs have no Ask button.
type agentAsker interface {
	AskAgent(ctx context.Context, id string) (string, error)
}

// agentScheduler is a Console that reports the agent's schedule and today's
// use of the daily budget.
type agentScheduler interface {
	AgentSchedule() any
}

func (s *server) agentAskRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/findings/{id}/agent", s.askAgent)
	mux.HandleFunc("GET /api/agent/schedule", s.agentSchedule)
}

func (s *server) askAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	html := wantsHTML(r)
	back := "/findings/" + url.PathEscape(id)
	answer := func(code int, key, msg string) {
		if html {
			http.Redirect(w, r, back+"?"+key+"="+url.QueryEscape(msg), http.StatusSeeOther)
			return
		}
		if code == http.StatusOK {
			writeJSON(w, code, map[string]string{"message": msg})
			return
		}
		writeJSON(w, code, map[string]string{"error": msg})
	}
	asker, ok := s.cfg.Recs.(agentAsker)
	if !ok || s.cfg.Recs == nil {
		answer(http.StatusNotFound, "problem", "This engine cannot run "+finding.Agent()+" on a finding.")
		return
	}
	repo := ""
	if it, err := s.cfg.Recs.Get(r.Context(), id); err == nil && it != nil {
		repo = it.Location.Repo
	}
	actor, msg, allowed := s.allow(r, scopeWrite, repo)
	if !allowed {
		answer(http.StatusUnauthorized, "problem", msg)
		return
	}
	note, err := asker.AskAgent(r.Context(), id)
	if err != nil {
		code := http.StatusBadRequest
		if strings.HasPrefix(err.Error(), "no finding") {
			code = http.StatusNotFound
		}
		text := err.Error()
		if errors.Is(err, book.ErrNothingToAsk) {
			text = "There is nothing for " + finding.Agent() + " to do on this finding: it already has a drop-in fix, or production does not point at code."
		}
		answer(code, "problem", strings.ToUpper(text[:1])+text[1:])
		return
	}
	s.event("agent", actor, "asked "+finding.Agent()+" about finding "+id)
	answer(http.StatusOK, "asked", note)
}

func (s *server) agentSchedule(w http.ResponseWriter, r *http.Request) {
	sch, ok := s.cfg.Console.(agentScheduler)
	if !ok || s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	writeJSON(w, http.StatusOK, sch.AgentSchedule())
}

// canAsk reports whether a finding's agent note invites asking the agent,
// and this engine can.
func (s *server) canAsk(it *book.Item) bool {
	if _, ok := s.cfg.Recs.(agentAsker); !ok || it == nil || it.Investigation == nil {
		return false
	}
	return strings.Contains(it.Investigation.Agent, "Ask "+finding.Agent())
}
