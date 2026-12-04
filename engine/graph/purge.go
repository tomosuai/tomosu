// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"fmt"
	"time"
)

// PurgeCount is how many rows of one kind of telemetry a purge removes.
type PurgeCount struct {
	Table string `json:"table"`
	What  string `json:"what"`
	Rows  int64  `json:"rows"`
}

// Purge deletes stored telemetry on request: spans, per-minute aggregates,
// exceptions and log templates. service limits it to the services of that
// name (in every environment); a zero cutoff takes everything, otherwise only
// what was last seen before it. Services, code links, findings and
// Accept/Reject decisions are kept. With apply false it only counts.
func (s *Store) Purge(service string, cutoff time.Time, apply bool) ([]PurgeCount, error) {
	svc := "1=1"
	var sargs []any
	if service != "" {
		svc = "service_id IN (SELECT id FROM services WHERE name = ?)"
		sargs = []any{service}
	}
	ops := "SELECT id FROM operations WHERE " + svc
	ms, sec := int64(1<<62), int64(1<<62)
	if !cutoff.IsZero() {
		ms, sec = cutoff.UnixMilli(), cutoff.Unix()/60*60
	}
	with := func(a ...any) []any { return append(append([]any{}, sargs...), a...) }
	parts := []struct {
		table, what, where string
		args               []any
	}{
		{"spans", "spans kept in detail", svc + " AND start < ?", with(ms)},
		{"op_minutes", "per-minute operation aggregates", "op_id IN (" + ops + ") AND minute < ?", with(sec)},
		{"edge_minutes", "per-minute dependency aggregates", "(caller_op IN (" + ops + ") OR callee_op IN (" + ops + ")) AND minute < ?", append(append(append([]any{}, sargs...), sargs...), sec)},
		{"metric_minutes", "per-minute metric aggregates", svc + " AND minute < ?", with(sec)},
		{"log_minutes", "per-minute log counts", "template_id IN (SELECT id FROM log_templates WHERE " + svc + ") AND minute < ?", with(sec)},
		{"exceptions", "exception templates", svc + " AND last_seen < ?", with(ms)},
		{"log_templates", "log message templates", svc + " AND last_seen < ?", with(ms)},
	}
	var out []PurgeCount
	for _, p := range parts {
		var n int64
		if !apply {
			if err := s.db.QueryRow("SELECT COUNT(*) FROM "+p.table+" WHERE "+p.where, p.args...).Scan(&n); err != nil {
				return out, fmt.Errorf("%s: %w", p.table, err)
			}
		} else {
			res, err := s.db.Exec("DELETE FROM "+p.table+" WHERE "+p.where, p.args...)
			if err != nil {
				return out, fmt.Errorf("%s: %w", p.table, err)
			}
			n, _ = res.RowsAffected()
		}
		out = append(out, PurgeCount{Table: p.table, What: p.what, Rows: n})
	}
	return out, nil
}
