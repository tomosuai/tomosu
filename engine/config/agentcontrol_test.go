// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseSchedule(t *testing.T) {
	for in, want := range map[string]Schedule{
		"":           {Mode: ScheduleContinuous},
		"continuous": {Mode: ScheduleContinuous},
		"Hourly":     {Mode: ScheduleEvery, Every: time.Hour},
		"daily":      {Mode: ScheduleEvery, Every: 24 * time.Hour},
		"every 6h":   {Mode: ScheduleEvery, Every: 6 * time.Hour},
		"30m":        {Mode: ScheduleEvery, Every: 30 * time.Minute},
		"on-signal":  {Mode: ScheduleOnSignal},
		"manual":     {Mode: ScheduleManual},
	} {
		got, err := ParseSchedule(in)
		if err != nil || got != want {
			t.Errorf("ParseSchedule(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"sometimes", "every 1m", "5m", "every"} {
		if _, err := ParseSchedule(bad); err == nil {
			t.Errorf("ParseSchedule(%q) should fail", bad)
		}
	}
}

// Unset settings keep today's behaviour, except the new daily cap.
func TestAgentControlDefaults(t *testing.T) {
	c := Default(t.TempDir())
	if s := c.LLM.RuntimeSchedule(); s.Mode != ScheduleContinuous {
		t.Errorf("default schedule = %+v", s)
	}
	if c.LLM.DailyCalls() != DefaultMaxDailyCalls || c.LLM.MaxDailyTokens != 0 || c.LLM.MinSeverity() != "High" {
		t.Errorf("defaults: calls %d tokens %d severity %s", c.LLM.DailyCalls(), c.LLM.MaxDailyTokens, c.LLM.MinSeverity())
	}
	if c.Run.IngestPaused() || c.Run.EvalInterval != 0 {
		t.Errorf("ingest paused or eval interval set by default")
	}
	for k, want := range map[string]string{"llm.runtime_schedule": "continuous", "llm.max_daily_calls": "200", "llm.max_daily_tokens": "0", "run.ingest": "on", "llm.runtime_min_severity": "high"} {
		if got := c.valueOf(k); got != want {
			t.Errorf("valueOf(%s) = %q, want %q", k, got, want)
		}
	}
}

func TestAgentControlSetAndValidate(t *testing.T) {
	c := Default(t.TempDir())
	for k, v := range map[string]string{"llm.runtime_schedule": "every 2h", "llm.max_daily_calls": "0", "llm.runtime_signals": "R08, E02",
		"llm.runtime_min_severity": "critical", "run.eval_interval": "5m", "run.ingest": "Paused"} {
		if err := c.Set(k, v); err != nil {
			t.Fatalf("Set(%s): %v", k, err)
		}
	}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	if c.LLM.DailyCalls() != 0 || !c.Run.IngestPaused() || c.LLM.RuntimeSchedule().Every != 2*time.Hour || strings.Join(c.LLM.RuntimeSignals, "|") != "R08|E02" {
		t.Errorf("values not applied: %+v %+v", c.LLM, c.Run)
	}
	found := false
	for _, s := range c.RunSettings() {
		found = found || (s.Flag == "eval-interval" && s.Value == "5m0s")
	}
	if !found {
		t.Errorf("run.eval_interval does not reach --eval-interval: %v", c.RunSettings())
	}
	for k, v := range map[string]string{"llm.runtime_schedule": "every 1m", "llm.max_daily_calls": "-1", "run.eval_interval": "2s",
		"run.ingest": "half", "llm.runtime_min_severity": "urgent"} {
		bad := Default(t.TempDir())
		if err := bad.Set(k, v); err != nil {
			continue
		}
		if err := bad.Check(); err == nil {
			t.Errorf("%s=%s should not pass the check", k, v)
		}
	}
}

// Saved from the console, the new settings load back as they were (a list
// saved as a plain string would stop the whole file from loading).
func TestAgentControlSavesAndLoadsBack(t *testing.T) {
	path := t.TempDir() + "/config.yaml"
	if err := os.WriteFile(path, []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveFile(path, map[string]string{"llm.runtime_signals": "R08,E02", "llm.runtime_schedule": "every 6h",
		"llm.max_daily_calls": "0", "run.ingest": "paused", "run.eval_interval": "2m"}); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	if strings.Join(c.LLM.RuntimeSignals, ",") != "R08,E02" || c.LLM.RuntimeSchedule().Every != 6*time.Hour ||
		c.LLM.DailyCalls() != 0 || !c.Run.IngestPaused() || c.Run.EvalInterval != 2*time.Minute {
		t.Fatalf("loaded back: %+v %+v", c.LLM, c.Run)
	}
}
