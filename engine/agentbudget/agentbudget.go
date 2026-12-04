// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package agentbudget keeps the agent's daily budget: how many model
// requests, and about how many tokens, the engine has sent today, against the
// caps in llm.max_daily_calls and llm.max_daily_tokens.
//
// Every model request takes from it before it is sent, whatever asked for it
// (the running engine's agent, a scan from the console or the command line),
// so the caps hold however the work is scheduled. The count is kept in the
// data folder's state database, so a restart does not reset it, and it starts
// again at local midnight.
package agentbudget

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/state"
)

// doc is the state database document holding today's usage.
const doc = "agent/daily-usage"

// Limits are the caps; 0 means no cap.
type Limits struct {
	Calls  int
	Tokens int
}

// Status is today's usage against the caps.
type Status struct {
	Day       string    `json:"day"`
	Calls     int       `json:"calls"`
	Tokens    int       `json:"tokens"`
	MaxCalls  int       `json:"max_calls"`
	MaxTokens int       `json:"max_tokens"`
	Exhausted bool      `json:"exhausted"`
	ResumeAt  time.Time `json:"resume_at"`
}

type usage struct {
	Day    string `json:"day"`
	Calls  int    `json:"calls"`
	Tokens int    `json:"tokens"`
}

// Budget is safe for concurrent use. A nil *Budget allows everything.
type Budget struct {
	db  *state.DB
	now func() time.Time
	mu  sync.Mutex
	// mem holds the usage when there is no database (a scan of an index file
	// with no data folder, tests).
	mem usage
}

var (
	opensMu sync.Mutex
	opens   = map[string]*Budget{}
)

// Open returns the budget kept in dataDir, the same one for every caller in
// this process. With dataDir empty, or a database that cannot be opened, the
// count is kept in memory only.
func Open(dataDir string) *Budget {
	opensMu.Lock()
	defer opensMu.Unlock()
	if b := opens[dataDir]; b != nil {
		return b
	}
	b := &Budget{now: time.Now}
	if dataDir != "" {
		if db, err := state.Open(dataDir); err == nil {
			b.db = db
		}
	}
	opens[dataDir] = b
	return b
}

// New returns a budget kept in memory only, with its own clock (tests).
func New(now func() time.Time) *Budget {
	if now == nil {
		now = time.Now
	}
	return &Budget{now: now}
}

func (b *Budget) day() string { return b.now().Format("2006-01-02") }

// load reads today's usage: from the database when there is one, so other
// processes on the same data folder (a scan run from the command line) are
// counted too. Called with b.mu held.
func (b *Budget) load() usage {
	u := b.mem
	if b.db != nil {
		if raw, ok, err := b.db.GetDoc(doc); err == nil && ok {
			_ = json.Unmarshal(raw, &u)
		}
	}
	if u.Day != b.day() {
		u = usage{Day: b.day()}
	}
	return u
}

func (b *Budget) store(u usage) {
	b.mem = u
	if b.db != nil {
		if raw, err := json.Marshal(u); err == nil {
			_ = b.db.PutDoc(doc, raw)
		}
	}
}

// Take reserves one request of about tokens estimated tokens. It reports
// false, and takes nothing, when that would go over either cap.
func (b *Budget) Take(tokens int, l Limits) bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	u := b.load()
	if (l.Calls > 0 && u.Calls+1 > l.Calls) || (l.Tokens > 0 && u.Tokens+tokens > l.Tokens) {
		return false
	}
	u.Calls++
	u.Tokens += tokens
	b.store(u)
	return true
}

// Status is today's usage. Exhausted is set when not even one more request
// fits under the request cap, or the token cap is used up.
func (b *Budget) Status(l Limits) Status {
	if b == nil {
		return Status{MaxCalls: l.Calls, MaxTokens: l.Tokens}
	}
	b.mu.Lock()
	u := b.load()
	b.mu.Unlock()
	s := Status{Day: u.Day, Calls: u.Calls, Tokens: u.Tokens, MaxCalls: l.Calls, MaxTokens: l.Tokens}
	s.Exhausted = (l.Calls > 0 && u.Calls >= l.Calls) || (l.Tokens > 0 && u.Tokens >= l.Tokens)
	now := b.now()
	s.ResumeAt = time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	return s
}
