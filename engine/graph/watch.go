// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"time"
)

// ServiceMinutes are a service's requests per minute, error rate and average
// duration, minute by minute from From (one value per minute, zero where the
// service served nothing). Fix safety compares them before and after a fix
// is deployed.
type ServiceMinutes struct {
	From      time.Time
	Requests  []float64
	ErrorRate []float64
	AvgMs     []float64
}

// ServiceSeries reads the per-minute numbers of the server and consumer
// operations of the service with this label ("prod / shop-api") between from
// and to. A service the engine has not seen gives nil.
func (s *Store) ServiceSeries(label string, from, to time.Time) (*ServiceMinutes, error) {
	svcs, err := s.services()
	if err != nil {
		return nil, err
	}
	var id int64
	for i, sv := range svcs {
		if sv.Label() == label {
			id = i
		}
	}
	if id == 0 {
		return nil, nil
	}
	f, t := from.Unix()/60, to.Unix()/60
	if t <= f {
		return nil, nil
	}
	n := int(t - f)
	out := &ServiceMinutes{From: time.Unix(f*60, 0).UTC(), Requests: make([]float64, n), ErrorRate: make([]float64, n), AvgMs: make([]float64, n)}
	rows, err := s.db.Query(`SELECT m.minute, sum(m.count), sum(m.errors), sum(m.sum_ms) FROM op_minutes m JOIN operations o ON o.id = m.op_id
		WHERE o.service_id = ? AND o.kind IN ('server', 'consumer') AND m.minute >= ? AND m.minute < ? GROUP BY m.minute`, id, f, t)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var minute, count, errs int64
		var sum float64
		if err := rows.Scan(&minute, &count, &errs, &sum); err != nil {
			return nil, err
		}
		i := int(minute - f)
		if i < 0 || i >= n || count == 0 {
			continue
		}
		out.Requests[i] = float64(count)
		out.ErrorRate[i] = round4(float64(errs) / float64(count))
		out.AvgMs[i] = round2(sum / float64(count))
	}
	return out, rows.Err()
}

func round4(v float64) float64 { return float64(int64(v*10000+0.5)) / 10000 }
