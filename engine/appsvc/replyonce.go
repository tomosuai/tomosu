// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import "sync"

// maxRepliedPulls bounds how many pull requests the service remembers having
// told that the workflow is missing. Past it, the oldest are forgotten (and
// could be told once more).
const maxRepliedPulls = 10_000

// pullKey is one pull request: the repository's id (stable across renames)
// and its number.
type pullKey struct {
	repoID int64
	pr     int
}

// pullSet remembers pull requests, in memory only, at most max of them: when
// it is full, the oldest is dropped. A restart forgets them all.
type pullSet struct {
	mu   sync.Mutex
	max  int
	seen map[pullKey]struct{}
	ring []pullKey // in the order they were added; next is the oldest once full
	next int
}

func newPullSet(max int) *pullSet {
	return &pullSet{max: max, seen: map[pullKey]struct{}{}}
}

// first records k and says whether it is new.
func (p *pullSet) first(k pullKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.seen[k]; ok {
		return false
	}
	if len(p.ring) < p.max {
		p.ring = append(p.ring, k)
	} else {
		delete(p.seen, p.ring[p.next])
		p.ring[p.next] = k
		p.next = (p.next + 1) % p.max
	}
	p.seen[k] = struct{}{}
	return true
}

// forget drops k, so the next first(k) is true again (a reply that could not
// be posted).
func (p *pullSet) forget(k pullKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.seen, k)
}

func (p *pullSet) len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.seen)
}
