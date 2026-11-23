package shop

import "sync"

type Ledger struct {
	mu      sync.Mutex
	rw      sync.RWMutex
	balance map[string]int
}

// Short critical section with an explicit unlock and no exit in between.
func (l *Ledger) Peek(id string) int {
	l.rw.RLock()
	v := l.balance[id]
	l.rw.RUnlock()
	return v
}

// Every early return unlocks first.
func (l *Ledger) Debit(id string, n int) bool {
	l.mu.Lock()
	if l.balance[id] < n {
		l.mu.Unlock()
		return false
	}
	l.balance[id] -= n
	l.mu.Unlock()
	return true
}

// Locked inside a loop, unlocked before each continue.
func (l *Ledger) Reset(ids []string) {
	for _, id := range ids {
		l.mu.Lock()
		if _, ok := l.balance[id]; !ok {
			l.mu.Unlock()
			continue
		}
		l.balance[id] = 0
		l.mu.Unlock()
	}
}

// The lock is taken for the caller, which releases it (documented hand-off).
func (l *Ledger) lockForBatch() {
	l.mu.Lock()
}
