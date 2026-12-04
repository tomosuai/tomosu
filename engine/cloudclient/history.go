// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"sort"
	"time"
)

// The engine keeps its own history of the scores the cloud returned, so the
// console can draw the PRI over time. It lives in the
// engine's state database next to the cached scores, keyed by the same
// opaque handles: no names, no code. It is never sent anywhere.

// HistoryPoint is one score at one moment: the PRI and each index with data.
type HistoryPoint struct {
	At      time.Time          `json:"at"`
	PRI     int                `json:"pri"`
	Band    string             `json:"band,omitempty"`
	Indices map[string]float64 `json:"indices,omitempty"`
}

const (
	// historyMax is the most points kept per target.
	historyMax = 1000
	// historyEvery is how often an unchanged score is recorded again, so a
	// chart's line reaches today.
	historyEvery = 6 * time.Hour
)

func pointOf(s Score, at time.Time) HistoryPoint {
	p := HistoryPoint{At: at.UTC(), PRI: s.PRI, Band: s.Band}
	for k, v := range s.Indices {
		if v.HasData {
			if p.Indices == nil {
				p.Indices = map[string]float64{}
			}
			p.Indices[k] = v.Value
		}
	}
	return p
}

func samePoint(a, b HistoryPoint) bool {
	if a.PRI != b.PRI || len(a.Indices) != len(b.Indices) {
		return false
	}
	for k, v := range a.Indices {
		if w, ok := b.Indices[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// AppendHistory records scores as of at: a point when a score changed, or
// when its last point is older than historyEvery. Points stay in time order,
// so scores of past scans (at in the past) fall into place.
func (s *Store) AppendHistory(scores []Score, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := map[string][]HistoryPoint{}
	_ = s.read("history", &h)
	changed := false
	for _, sc := range scores {
		if sc.Handle == "" {
			continue
		}
		p := pointOf(sc, at)
		pts := h[sc.Handle]
		i := sort.Search(len(pts), func(i int) bool { return pts[i].At.After(p.At) })
		if i > 0 {
			prev := pts[i-1]
			if prev.At.Equal(p.At) || (samePoint(prev, p) && p.At.Sub(prev.At) < historyEvery) {
				continue
			}
		}
		pts = append(pts, HistoryPoint{})
		copy(pts[i+1:], pts[i:])
		pts[i] = p
		if len(pts) > historyMax {
			pts = pts[len(pts)-historyMax:]
		}
		h[sc.Handle] = pts
		changed = true
	}
	if !changed {
		return nil
	}
	return s.write("history", h)
}

// History returns every target's points by handle, oldest first.
func (s *Store) History() map[string][]HistoryPoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := map[string][]HistoryPoint{}
	_ = s.read("history", &h)
	return h
}

// Target is one repository or service with its score and history, for the
// console. Names are known only on this engine (from its own measurements).
type Target struct {
	Kind, Name string
	Score      Score
	History    []HistoryPoint
}

// Targets are the targets of the last sync that have a score, with their
// history. Empty when nobody is signed in or before the first sync.
func (l *Link) Targets() []Target {
	if l.session() == nil {
		return nil
	}
	l.mu.Lock()
	names := make(map[string][2]string, len(l.names))
	for k, v := range l.names {
		names[k] = v
	}
	l.mu.Unlock()
	hist := l.store.History()
	var out []Target
	for _, sc := range l.store.Scores().Scores {
		n, ok := names[sc.Handle]
		if !ok {
			continue
		}
		out = append(out, Target{Kind: n[0], Name: n[1], Score: sc, History: hist[sc.Handle]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ForgetHandle drops one target's history, for a repository removed from
// the app.
func (s *Store) ForgetHandle(handle string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := map[string][]HistoryPoint{}
	if s.read("history", &h) != nil {
		return nil
	}
	if _, ok := h[handle]; !ok {
		return nil
	}
	delete(h, handle)
	return s.write("history", h)
}
