// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/rules"
)

type staticRules struct{}

func (staticRules) Current() ([]*rules.Check, string) { return nil, "v1" }

func countingBook(t *testing.T, ttl time.Duration) (*Book, *int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	b := New(Config{
		Code:  codestore.Open(t.TempDir(), nil),
		Rules: staticRules{},
		Runtime: func(string) ([]finding.Finding, error) {
			mu.Lock()
			defer mu.Unlock()
			n++
			return nil, nil
		},
		ListCache: ttl,
	})
	return b, &n
}

// A page lists open, accepted and rejected findings in one go; with a cache
// the list is built once, and with none it is built each time.
func TestJoinedListIsReusedWithinTheCacheTime(t *testing.T) {
	ctx := context.Background()
	checks := map[string]*rules.Check{}

	b, n := countingBook(t, time.Minute)
	for i := 0; i < 3; i++ {
		if _, _, err := b.joinedList(ctx, checks); err != nil {
			t.Fatal(err)
		}
	}
	if *n != 1 {
		t.Errorf("built %d times with a cache, want 1", *n)
	}

	b, n = countingBook(t, 0)
	for i := 0; i < 3; i++ {
		if _, _, err := b.joinedList(ctx, checks); err != nil {
			t.Fatal(err)
		}
	}
	if *n != 3 {
		t.Errorf("built %d times with no cache, want 3", *n)
	}

	b, n = countingBook(t, 20*time.Millisecond)
	_, _, _ = b.joinedList(ctx, checks)
	time.Sleep(40 * time.Millisecond)
	_, _, _ = b.joinedList(ctx, checks)
	if *n != 2 {
		t.Errorf("built %d times across the cache time, want 2", *n)
	}
}

// Calls that arrive while the list is being built wait for it and share it.
func TestJoinedListConcurrentCallsShareOneBuild(t *testing.T) {
	b, n := countingBook(t, time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = b.joinedList(context.Background(), map[string]*rules.Check{})
		}()
	}
	wg.Wait()
	if *n != 1 {
		t.Errorf("built %d times for 8 concurrent calls, want 1", *n)
	}
}
