// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Deleting stored data on request (Indexes & storage → Delete stored data).
// It counts first; deleting takes an admin and the word "delete".

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// PurgeRequest names what to delete.
type PurgeRequest struct {
	Runtime bool `json:"runtime"`
	Memory  bool `json:"memory"`
	Events  bool `json:"events"`
	// Service limits the runtime part to one service (every environment).
	Service string `json:"service,omitempty"`
	// Before keeps what is newer; zero deletes everything named.
	Before time.Time `json:"before,omitempty"`
}

// PurgeLine is what one part of a purge counted or deleted.
type PurgeLine struct {
	Store string `json:"store"`
	What  string `json:"what"`
	Rows  int64  `json:"rows"`
}

// Purger deletes stored data. With apply false it only counts.
type Purger interface {
	Purge(req PurgeRequest, apply bool) ([]PurgeLine, error)
}

func (s *server) purgeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/purge", s.purge)
}

// purgeAges are the choices of the console's form.
var purgeAges = map[string]time.Duration{"all": 0, "1d": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

func (s *server) purge(w http.ResponseWriter, r *http.Request) {
	actor, msg, ok := s.allow(r, scopeAdmin, "")
	if !ok {
		redirectOr(w, r, "/indexes", http.StatusUnauthorized, msg, nil)
		return
	}
	if s.cfg.Purge == nil {
		redirectOr(w, r, "/indexes", http.StatusNotFound, "deleting stored data is not available here", nil)
		return
	}
	req := PurgeRequest{Runtime: r.FormValue("runtime") != "", Memory: r.FormValue("memory") != "", Events: r.FormValue("events") != "",
		Service: strings.TrimSpace(r.FormValue("service"))}
	if !req.Runtime && !req.Memory && !req.Events {
		redirectOr(w, r, "/indexes", http.StatusBadRequest, "choose what to delete", nil)
		return
	}
	if req.Service != "" && !req.Runtime {
		redirectOr(w, r, "/indexes", http.StatusBadRequest, "a service applies to runtime data", nil)
		return
	}
	age, known := purgeAges[r.FormValue("older")]
	if !known && r.FormValue("older") != "" {
		redirectOr(w, r, "/indexes", http.StatusBadRequest, "older than: all, 1d, 7d or 30d", nil)
		return
	}
	if age > 0 {
		req.Before = time.Now().Add(-age)
	}
	apply := r.FormValue("action") == "delete"
	if apply && r.FormValue("confirm") != "delete" {
		redirectOr(w, r, "/indexes", http.StatusBadRequest, "type delete to confirm", nil)
		return
	}
	lines, err := s.cfg.Purge.Purge(req, apply)
	if err != nil {
		redirectOr(w, r, "/indexes", http.StatusInternalServerError, err.Error(), nil)
		return
	}
	var parts []string
	var rows int64
	for _, l := range lines {
		rows += l.Rows
		if l.Rows > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", l.Rows, l.What))
		}
	}
	summary := strings.Join(parts, "; ")
	if summary == "" {
		summary = "nothing"
	}
	if apply {
		s.event("purge", actor, "deleted "+summary)
		redirectOr(w, r, "/indexes", http.StatusOK, "Deleted "+summary+".", map[string]any{"deleted": true, "lines": lines, "rows": rows})
		return
	}
	redirectOr(w, r, "/indexes", http.StatusOK, "Would delete "+summary+". Nothing was deleted yet.", map[string]any{"deleted": false, "lines": lines, "rows": rows})
}
