// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package events

import (
	"testing"
	"time"
)

func TestPurgeEventsBeforeACutoff(t *testing.T) {
	s, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	if err := s.Add(Event{At: now.AddDate(0, 0, -10), Kind: KindScan}, Event{At: now, Kind: KindScan}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Purge(now.AddDate(0, 0, -1), false); err != nil || n != 1 {
		t.Fatalf("dry run counts the older event: %d %v", n, err)
	}
	if n, _ := s.Purge(time.Time{}, false); n != 2 {
		t.Fatalf("a dry run deletes nothing: %d left", n)
	}
	if n, err := s.Purge(now.AddDate(0, 0, -1), true); err != nil || n != 1 {
		t.Fatalf("deletes the older event: %d %v", n, err)
	}
	if n, _ := s.Purge(time.Time{}, true); n != 1 {
		t.Fatalf("no cutoff deletes the rest: %d", n)
	}
}
