// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book

// When Tomosu Agent may start work in the running engine: its schedule
// (llm.runtime_schedule), the daily model budget, and findings someone asked
// it about. Without a gate (Config.AgentGate nil) the agent works
// continuously, as it always has.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
)

// Agent schedule modes (AgentGate.Mode), matching llm.runtime_schedule.
const (
	GateContinuous = "continuous"
	GateEvery      = "every"
	GateOnSignal   = "on-signal"
	GateManual     = "manual"
)

// AgentGate is the agent's schedule and budget as they are now.
type AgentGate struct {
	// Mode is GateContinuous (also when empty), GateEvery, GateOnSignal or
	// GateManual; Every is the interval for GateEvery.
	Mode  string
	Every time.Duration
	// MinSeverity (Critical, High or Low) and Signals (prefixes of a routed
	// signal's id or category; empty: any) choose what GateOnSignal works on.
	MinSeverity string
	Signals     []string
	// Label is the schedule as people read it ("every hour").
	Label string
	// BudgetOut is set while the daily model budget is used up; nothing
	// starts, asked or not, until ResumeAt.
	BudgetOut bool
	ResumeAt  time.Time
}

// ErrNothingToAsk is returned by AskAgent for a finding the agent has no work
// to do on.
var ErrNothingToAsk = errors.New("nothing for the agent to do on this finding")

// scheduleDoc keeps the next scheduled run across restarts.
const scheduleDoc = "agent/schedule"

// window is the run window of an interval schedule: it opens when the next
// run is due and closes once nothing is waiting or being worked on.
type window struct {
	Open     bool      `json:"open"`
	OpenedAt time.Time `json:"opened_at"`
	NextAt   time.Time `json:"next_at"`
	loaded   bool
}

func (b *Book) gate() AgentGate {
	if b.cfg.AgentGate == nil {
		return AgentGate{Mode: GateContinuous}
	}
	g := b.cfg.AgentGate()
	if g.Mode == "" {
		g.Mode = GateContinuous
	}
	return g
}

// openWindow opens an interval schedule's window when its run is due. Called
// with b.mu held, at the start of a pass.
func (b *Book) openWindow(g AgentGate, now time.Time) {
	if g.Mode != GateEvery {
		return
	}
	b.loadWindow()
	if !b.win.Open && !now.Before(b.win.NextAt) {
		b.win.Open, b.win.OpenedAt = true, now
		b.saveWindow()
	}
}

// closeWindow closes an open window when a pass left nothing queued and
// nothing is in flight, and sets the next run. Called with b.mu held.
func (b *Book) closeWindow(g AgentGate, now time.Time, queued bool) {
	if g.Mode != GateEvery || !b.win.Open || queued || len(b.inflight) > 0 || g.Every <= 0 {
		return
	}
	next := b.win.OpenedAt.Add(g.Every)
	if !next.After(now) {
		next = now.Add(g.Every)
	}
	b.win.Open, b.win.NextAt = false, next
	b.saveWindow()
}

func (b *Book) loadWindow() {
	if b.win.loaded {
		return
	}
	b.win.loaded = true
	if db := b.agentDB(); db != nil {
		if raw, ok, err := db.GetDoc(scheduleDoc); err == nil && ok {
			_ = json.Unmarshal(raw, &b.win)
		}
	}
}

func (b *Book) saveWindow() {
	if db := b.agentDB(); db != nil {
		if raw, err := json.Marshal(b.win); err == nil {
			_ = db.PutDoc(scheduleDoc, raw)
		}
	}
}

// mayStart says whether the agent may start work on f now, and when not,
// the note to show on it. Called with b.mu held.
func (b *Book) mayStart(g AgentGate, f finding.Finding, what string) (bool, string) {
	agent := finding.Agent()
	if g.BudgetOut {
		return false, fmt.Sprintf("The daily model budget is used up; %s %s from %s (llm.max_daily_calls)",
			agent, what, g.ResumeAt.Local().Format("15:04"))
	}
	if b.askedFor[f.ID] {
		return true, ""
	}
	switch g.Mode {
	case GateEvery:
		if b.win.Open {
			return true, ""
		}
		return false, fmt.Sprintf("Queued for %s: it works %s, next at %s. Ask %s on this finding to start now",
			agent, firstNonEmpty(g.Label, "on a schedule"), b.win.NextAt.Local().Format("Jan 2 15:04"), agent)
	case GateOnSignal:
		if onSignal(g, f) {
			return true, ""
		}
		return false, fmt.Sprintf("%s works only on %s findings%s (llm.runtime_schedule: on-signal). Ask %s on this finding to start now",
			agent, severityFloor(g.MinSeverity), signalsNote(g.Signals), agent)
	case GateManual:
		return false, fmt.Sprintf("%s works only when asked (llm.runtime_schedule: manual). Ask %s on this finding to start",
			agent, agent)
	}
	return true, ""
}

// onSignal reports whether f is at least the gate's severity and, when the
// gate names signals, has one of them routed to it.
func onSignal(g AgentGate, f finding.Finding) bool {
	min := firstNonEmpty(g.MinSeverity, finding.SeverityHigh)
	if finding.SeverityRank(finding.SeverityOf(f)) > finding.SeverityRank(min) {
		return false
	}
	if len(g.Signals) == 0 {
		return true
	}
	ids := []string{f.CheckID, f.Category}
	if f.Investigation != nil {
		ids = append(ids, f.Investigation.Signals...)
	}
	for _, want := range g.Signals {
		want = strings.TrimSpace(want)
		for _, id := range ids {
			if want != "" && strings.HasPrefix(strings.ToLower(id), strings.ToLower(want)) {
				return true
			}
		}
	}
	return false
}

func severityFloor(min string) string {
	switch min {
	case finding.SeverityCritical:
		return "Critical"
	case finding.SeverityLow:
		return "any severity of"
	}
	return "High and Critical"
}

func signalsNote(signals []string) string {
	if len(signals) == 0 {
		return ""
	}
	return " with signal " + strings.Join(signals, ", ")
}

// AskAgent asks Tomosu Agent to work on one finding now, whatever its
// schedule (the daily budget still applies). It answers what will happen.
func (b *Book) AskAgent(ctx context.Context, id string) (string, error) {
	it, err := b.Get(ctx, id)
	if err != nil {
		return "", err
	}
	if it == nil {
		return "", fmt.Errorf("no finding %s", id)
	}
	f := it.Finding
	runtimeCause := agentRuntimeEligible(f) && f.Investigation != nil && len(f.Investigation.Suspects) > 0
	if !runtimeCause && !needsRuntimeDraft(f) {
		return "", ErrNothingToAsk
	}
	hook := b.cfg.Draft != nil
	if runtimeCause {
		hook = b.cfg.Investigate != nil
	}
	if why := b.agentBlocked(hook, f.Location.Repo, f.Location.Commit); why != "" {
		return "", errors.New(why)
	}
	g := b.gate()
	if g.BudgetOut {
		return "", fmt.Errorf("the daily model budget is used up; %s starts again at %s", finding.Agent(), g.ResumeAt.Local().Format("15:04"))
	}
	b.mu.Lock()
	b.askedFor[f.ID] = true
	// An earlier answer that found nothing is not waited out: asking is
	// asking again.
	if runtimeCause {
		if ans, ok := b.agentRT[agentKey(f)]; ok && len(ans.Findings) == 0 {
			delete(b.agentRT, agentKey(f))
		}
	} else if ans, ok := b.agentRT[draftKey(f)]; ok && !hasDraft(ans) {
		delete(b.agentRT, draftKey(f))
	}
	b.mu.Unlock()
	b.dropJoined()
	if runtimeCause {
		return finding.Agent() + " is looking for the cause of this production problem now.", nil
	}
	return finding.Agent() + " is drafting a fix for this finding now.", nil
}

// started clears a finding's request once its work has begun. Called with
// b.mu held.
func (b *Book) started(id string) { delete(b.askedFor, id) }

// AgentWindow is an interval schedule's state: whether a run is under way,
// and when the next one is due (zero: due now).
func (b *Book) AgentWindow() (open bool, next time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadWindow()
	return b.win.Open, b.win.NextAt
}
