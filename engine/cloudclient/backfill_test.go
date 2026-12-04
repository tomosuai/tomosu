// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/pri"
)

type historyCollector struct {
	collector
	at []time.Time
}

func (h historyCollector) History(_ context.Context, repo string) ([]Dated, error) {
	var out []Dated
	for _, at := range h.at {
		out = append(out, Dated{At: at, RulesVersion: "v0", Measurement: sampleMeasurements()[0]})
	}
	return out, nil
}

func TestBackfillSendsSavedScansWithTheirDates(t *testing.T) {
	cloud := newFakeCloud()
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	l, _ := newLink(t, srv, Options{})
	newer, older := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	l.col = historyCollector{collector: collector{sampleMeasurements()}, at: []time.Time{newer, older}}
	if _, err := l.Backfill(context.Background(), "acme/payments-private"); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("backfill before sign-in: %v", err)
	}
	signIn(t, cloud, l)
	n, err := l.Backfill(context.Background(), "acme/payments-private")
	if err != nil || n != 2 || cloud.postCalls.Load() != 2 {
		t.Fatalf("n=%d err=%v posts=%d", n, err, cloud.postCalls.Load())
	}
	// The last one sent is the newest, with its own date, marked as a backfill,
	// and with no name in it.
	var p pri.Payload
	if err := json.Unmarshal(cloud.posted, &p); err != nil || !p.Backfill || p.MeasuredAt != newer.Format(time.RFC3339) || p.RulesVersion != "v0" {
		t.Fatalf("payload = %+v (%v)", p, err)
	}
	if strings.Contains(string(cloud.posted), "acme") || strings.Contains(string(cloud.posted), "checkout.py") {
		t.Error("a backfill carries no names")
	}
	// A collector that keeps no scans offers no backfill.
	l.col = collector{sampleMeasurements()}
	if _, err := l.Backfill(context.Background(), "acme/payments-private"); !errors.Is(err, ErrNoHistory) {
		t.Errorf("err = %v", err)
	}
}
