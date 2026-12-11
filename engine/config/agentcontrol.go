// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package config

// When the running engine's agent works, how much it may spend in a day, and
// whether the engine takes in OpenTelemetry data. All of these are read each
// time they are used, so a change applies at once.

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Agent schedules (llm.runtime_schedule): when Tomosu Agent works on what
// the running engine finds. The default is continuous.
const (
	ScheduleContinuous = "continuous"
	ScheduleHourly     = "hourly"
	ScheduleDaily      = "daily"
	ScheduleOnSignal   = "on-signal"
	ScheduleManual     = "manual"
)

// MinScheduleEvery is the shortest interval llm.runtime_schedule accepts, so
// a typo cannot turn into a schedule as busy as continuous.
const MinScheduleEvery = 10 * time.Minute

// DefaultMaxDailyCalls is llm.max_daily_calls when it is not set: model
// requests a day across everything the engine does with the model. 0 in a
// file turns the cap off.
const DefaultMaxDailyCalls = 200

// Who may read the console (run.console_read).
const (
	ConsoleReadAuto   = "auto"
	ConsoleReadSignIn = "sign-in"
	ConsoleReadOpen   = "open"
)

// Ingest modes (run.ingest).
const (
	IngestOn     = "on"
	IngestPaused = "paused"
)

// Schedule is llm.runtime_schedule, parsed.
type Schedule struct {
	// Mode is continuous, every (Every is set), on-signal or manual.
	Mode  string
	Every time.Duration
}

// ScheduleEvery is Schedule.Mode for a schedule that runs every interval.
const ScheduleEvery = "every"

// ParseSchedule reads a llm.runtime_schedule value: continuous (or empty),
// hourly, daily, every <duration> or a plain duration (6h), on-signal or
// manual.
func ParseSchedule(v string) (Schedule, error) {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case "", ScheduleContinuous:
		return Schedule{Mode: ScheduleContinuous}, nil
	case ScheduleHourly:
		return Schedule{Mode: ScheduleEvery, Every: time.Hour}, nil
	case ScheduleDaily:
		return Schedule{Mode: ScheduleEvery, Every: 24 * time.Hour}, nil
	case ScheduleOnSignal, "on_signal", "onsignal":
		return Schedule{Mode: ScheduleOnSignal}, nil
	case ScheduleManual:
		return Schedule{Mode: ScheduleManual}, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(s, "every")))
	if err != nil {
		return Schedule{}, fmt.Errorf("llm.runtime_schedule %q is not valid; use continuous, hourly, daily, every <duration> (for example every 6h), on-signal or manual", v)
	}
	if d < MinScheduleEvery {
		return Schedule{}, fmt.Errorf("llm.runtime_schedule %q is too short; use at least %s", v, MinScheduleEvery)
	}
	return Schedule{Mode: ScheduleEvery, Every: d}, nil
}

// String is the schedule as people read it.
func (s Schedule) String() string {
	switch s.Mode {
	case ScheduleEvery:
		switch s.Every {
		case time.Hour:
			return "every hour"
		case 24 * time.Hour:
			return "every 24 hours"
		}
		return "every " + shortDuration(s.Every)
	case ScheduleOnSignal:
		return "on matching signals"
	case ScheduleManual:
		return "only when asked"
	}
	return ScheduleContinuous
}

// RuntimeSchedule is the agent's schedule. A value that does not parse (it
// cannot get past validation) reads as continuous.
func (l LLM) RuntimeSchedule() Schedule {
	s, err := ParseSchedule(l.RuntimeScheduleValue)
	if err != nil {
		return Schedule{Mode: ScheduleContinuous}
	}
	return s
}

// MinSeverity is the lowest severity the on-signal schedule works on:
// Critical, High (the default) or Low.
func (l LLM) MinSeverity() string {
	switch strings.ToLower(strings.TrimSpace(l.RuntimeMinSeverity)) {
	case "critical":
		return "Critical"
	case "low", "any", "all":
		return "Low"
	}
	return "High"
}

// DailyCalls is the most model requests a day (0: no cap).
func (l LLM) DailyCalls() int {
	if l.MaxDailyCalls == nil {
		return DefaultMaxDailyCalls
	}
	return *l.MaxDailyCalls
}

// IngestPaused reports whether the engine drops OpenTelemetry data instead of
// taking it in (run.ingest: paused).
func (r Run) IngestPaused() bool {
	return strings.EqualFold(strings.TrimSpace(r.Ingest), IngestPaused)
}

// validateAgentControl checks the schedule, the daily budget, the evaluation
// interval and the ingest switch.
func (c *Config) validateAgentControl() error {
	if _, err := ParseSchedule(c.LLM.RuntimeScheduleValue); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(c.LLM.RuntimeMinSeverity)) {
	case "", "critical", "high", "low", "any", "all":
	default:
		return fmt.Errorf("llm.runtime_min_severity %q is not valid; use critical, high or low", c.LLM.RuntimeMinSeverity)
	}
	if (c.LLM.MaxDailyCalls != nil && *c.LLM.MaxDailyCalls < 0) || c.LLM.MaxDailyTokens < 0 {
		return errors.New("llm.max_daily_calls and llm.max_daily_tokens cannot be negative (0 means no cap)")
	}
	if c.Run.EvalInterval < 0 || (c.Run.EvalInterval > 0 && c.Run.EvalInterval < MinEvalInterval) {
		return fmt.Errorf("run.eval_interval %s is too short; use at least %s", c.Run.EvalInterval, MinEvalInterval)
	}
	if c.Run.EvalInterval > MaxEvalInterval {
		return fmt.Errorf("run.eval_interval %s is too long; use at most %s, or the windows signals compare go stale", c.Run.EvalInterval, MaxEvalInterval)
	}
	switch strings.ToLower(strings.TrimSpace(c.Run.Ingest)) {
	case "", IngestOn, IngestPaused:
	default:
		return fmt.Errorf("run.ingest %q is not valid; use on or paused", c.Run.Ingest)
	}
	return nil
}

// Bounds on run.eval_interval.
const (
	MinEvalInterval = 10 * time.Second
	MaxEvalInterval = time.Hour
)
