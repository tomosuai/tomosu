// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// The agent's schedule and daily budget, and the ingest switch, as the
// console's Setup health, its Agent page and `agent status` show them.

import (
	"fmt"
	"time"

	"github.com/tomosuai/tomosu/engine/agentbudget"
	"github.com/tomosuai/tomosu/engine/config"
)

// agentControl is what `agent status` and GET /api/agent/schedule answer.
type agentControl struct {
	Enabled    bool               `json:"enabled"`
	Schedule   string             `json:"schedule"`
	Mode       string             `json:"mode"`
	Every      string             `json:"every,omitempty"`
	NextRun    *time.Time         `json:"next_run,omitempty"`
	RunningNow bool               `json:"running_now,omitempty"`
	OnSignal   *onSignalSettings  `json:"on_signal,omitempty"`
	Budget     agentbudget.Status `json:"budget"`
	Ingest     string             `json:"ingest"`
	Summary    string             `json:"summary"`
}

type onSignalSettings struct {
	MinSeverity string   `json:"min_severity"`
	Signals     []string `json:"signals,omitempty"`
}

// agentControlOf describes cfg's schedule and today's budget in dataDir.
// open and next are an interval schedule's window (Book.AgentWindow).
func agentControlOf(cfg *config.Config, dataDir string, open bool, next time.Time) agentControl {
	sch := cfg.LLM.RuntimeSchedule()
	l := agentbudget.Limits{Calls: cfg.LLM.DailyCalls(), Tokens: cfg.LLM.MaxDailyTokens}
	a := agentControl{Enabled: cfg.LLM.Enabled, Schedule: sch.String(), Mode: sch.Mode,
		Budget: agentbudget.Open(dataDir).Status(l), Ingest: firstNonEmpty(cfg.Run.Ingest, config.IngestOn)}
	if sch.Mode == config.ScheduleEvery {
		a.Every = sch.Every.String()
		a.RunningNow = open
		if !open {
			n := next
			if n.IsZero() || n.Before(time.Now()) {
				n = time.Now()
			}
			a.NextRun = &n
		}
	}
	if sch.Mode == config.ScheduleOnSignal {
		a.OnSignal = &onSignalSettings{MinSeverity: cfg.LLM.MinSeverity(), Signals: cfg.LLM.RuntimeSignals}
	}
	a.Summary = a.summary()
	return a
}

func (a agentControl) summary() string {
	s := a.Schedule
	switch {
	case a.RunningNow:
		s += " · working through its queue now"
	case a.NextRun != nil:
		s += " · next run " + a.NextRun.Local().Format("Jan 2 15:04")
	case a.OnSignal != nil:
		s += " · " + a.OnSignal.MinSeverity + " and above"
		if len(a.OnSignal.Signals) > 0 {
			s += fmt.Sprintf(" with signal %v", a.OnSignal.Signals)
		}
	}
	return s + " · " + budgetLine(a.Budget)
}

// budgetLine is today's use of the daily budget in a few words.
func budgetLine(b agentbudget.Status) string {
	used := fmt.Sprintf("%d model request(s) today", b.Calls)
	if b.MaxCalls > 0 {
		used = fmt.Sprintf("%d of %d model requests today", b.Calls, b.MaxCalls)
	}
	if b.MaxTokens > 0 {
		used += fmt.Sprintf(", about %d of %d tokens", b.Tokens, b.MaxTokens)
	}
	if b.Exhausted {
		used += "; used up, starts again at " + b.ResumeAt.Local().Format("15:04")
	}
	return used
}

// AgentSchedule answers GET /api/agent/schedule.
func (c *console) AgentSchedule() any { return c.agentControl() }
