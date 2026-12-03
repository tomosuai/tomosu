// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tomosuai/tomosu/engine/pri"
)

// Dated is the measurement of one saved scan, with when the scan was made.
type Dated struct {
	At           time.Time
	RulesVersion string
	Measurement  pri.Measurement
}

// HistoryCollector measures a repository's saved scans. It is optional: a
// collector without it simply offers no backfill.
type HistoryCollector interface {
	History(ctx context.Context, repo string) ([]Dated, error)
}

// ErrNoHistory says this engine keeps no saved scans to score.
var ErrNoHistory = errors.New("this engine keeps no saved scans")

// Backfill sends the measurements of a repository's saved scans, oldest
// first, each with its own date and marked as a backfill, so a repository
// scanned before anyone signed up gets a history. It returns how many were
// sent. The payload is the same as a sync's: opaque handles and numbers.
func (l *Link) Backfill(ctx context.Context, repo string) (int, error) {
	hc, ok := l.col.(HistoryCollector)
	if !ok {
		return 0, ErrNoHistory
	}
	if !l.cfg.SendPRI {
		return 0, errors.New("the PRI channel is off (cloud.channels.pri)")
	}
	se := l.session()
	if se == nil {
		return 0, ErrNotSignedIn
	}
	c, err := l.client()
	if err != nil {
		return 0, err
	}
	id, err := l.store.Identity()
	if err != nil {
		return 0, err
	}
	ds, err := hc.History(ctx, repo)
	if err != nil {
		return 0, err
	}
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].At.Before(ds[j].At) })
	n := 0
	for _, d := range ds {
		targets := pri.BuildPayload(id.Salt, []pri.Measurement{d.Measurement})
		if len(targets) == 0 {
			continue
		}
		p := pri.Payload{PayloadVersion: pri.PayloadVersion, EngineVersion: l.cfg.Version, RulesVersion: d.RulesVersion,
			MeasuredAt: d.At.UTC().Format(time.RFC3339), Backfill: true, Targets: targets}
		res, err := c.PostMeasurements(ctx, se.Token, p)
		if err == nil {
			// The scores of a past scan go into the history at its date.
			_ = l.store.AppendHistory(res.Scores, d.At)
		}
		if err != nil {
			if n > 0 {
				l.Trigger()
			}
			return n, err
		}
		n++
	}
	if n > 0 {
		l.store.LogTransfer(Transfer{What: "Past scans", Detail: fmt.Sprintf("Measurements of %d saved scan%s of 1 repository, with their dates: an opaque handle and numbers. No code, names, paths or secrets.", n, map[bool]string{true: "", false: "s"}[n == 1])})
		l.Trigger() // fetch the scores again
	}
	return n, nil
}
