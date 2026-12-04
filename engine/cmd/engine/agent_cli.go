// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// `agent` and `ingest`: when the running engine's agent works and how much it
// may spend in a day, asking it about one finding now, and pausing the
// OpenTelemetry data the engine takes in. The settings these change are the
// same as on the Settings page (and `settings set`); all apply at once.

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

const agentUsage = "usage: agent status | agent ask <finding-id> | agent schedule continuous|hourly|daily|every <duration>|on-signal|manual [--min-severity critical|high|low] [--signals R08,E02] | agent budget <requests-a-day> [--tokens N]   (0 = no cap)"

func runAgent(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		return usageError{agentUsage}
	}
	c := newConsoleCmd("agent " + args[0])
	minSev := c.fs.String("min-severity", "", "schedule on-signal: the lowest severity worked on: critical, high or low")
	signals := c.fs.String("signals", "", "schedule on-signal: only these signal ids or categories, comma-separated (\"\" clears them)")
	tokens := c.fs.Int("tokens", -1, "budget: also cap estimated tokens a day (0 = no cap)")
	pos, err := c.parse(args[1:])
	if err != nil {
		return err
	}
	switch args[0] {
	case "status":
		var a agentControl
		if err := c.client(false).get("/api/agent/schedule", &a); err != nil {
			return engineErr(err)
		}
		if *c.asJSON {
			return writeJSONOut(out, a)
		}
		agent := finding.Agent()
		if !a.Enabled {
			fmt.Fprintf(out, "%s: off (Settings → %s, or llm.enabled)\n", agent, agent)
		}
		fmt.Fprintf(out, "Schedule:  %s\n", a.Schedule)
		switch {
		case a.RunningNow:
			fmt.Fprintln(out, "Next run:  under way now")
		case a.NextRun != nil:
			fmt.Fprintf(out, "Next run:  %s\n", a.NextRun.Local().Format("2006-01-02 15:04"))
		}
		if a.OnSignal != nil {
			sig := "any signal"
			if len(a.OnSignal.Signals) > 0 {
				sig = strings.Join(a.OnSignal.Signals, ", ")
			}
			fmt.Fprintf(out, "Works on:  %s and above, %s\n", a.OnSignal.MinSeverity, sig)
		}
		fmt.Fprintf(out, "Today:     %s\n", budgetLine(a.Budget))
		fmt.Fprintf(out, "Ingest:    %s\n", a.Ingest)
		return nil
	case "ask":
		if len(pos) != 1 {
			return usageError{"usage: agent ask <finding-id>"}
		}
		return c.post(out, "/api/findings/"+url.PathEscape(pos[0])+"/agent", url.Values{}, false, "asked")
	case "schedule":
		if len(pos) == 0 {
			return usageError{agentUsage}
		}
		value := strings.Join(pos, " ")
		if _, err := config.ParseSchedule(value); err != nil {
			return usageError{err.Error()}
		}
		form := url.Values{"set.llm.runtime_schedule": {value}}
		if *minSev != "" {
			form.Set("set.llm.runtime_min_severity", *minSev)
		}
		if flagGiven(c, "signals") {
			form.Set("set.llm.runtime_signals", *signals)
		}
		return c.post(out, "/api/settings", form, false, "saved")
	case "budget":
		if len(pos) != 1 {
			return usageError{agentUsage}
		}
		if n, err := strconv.Atoi(pos[0]); err != nil || n < 0 {
			return usageError{"agent budget takes a number of model requests a day (0 = no cap), got " + pos[0]}
		}
		form := url.Values{"set.llm.max_daily_calls": {pos[0]}}
		if *tokens >= 0 {
			form.Set("set.llm.max_daily_tokens", strconv.Itoa(*tokens))
		}
		return c.post(out, "/api/settings", form, false, "saved")
	}
	return usageError{agentUsage}
}

const ingestUsage = "usage: ingest status | ingest pause | ingest resume"

func runIngest(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		return usageError{ingestUsage}
	}
	c := newConsoleCmd("ingest " + args[0])
	if _, err := c.parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "status":
		var a agentControl
		if err := c.client(false).get("/api/agent/schedule", &a); err != nil {
			return engineErr(err)
		}
		if *c.asJSON {
			return writeJSONOut(out, map[string]string{"ingest": a.Ingest})
		}
		fmt.Fprintf(out, "Taking in OpenTelemetry data: %s\n", a.Ingest)
		if a.Ingest == config.IngestPaused {
			fmt.Fprintf(out, "Data that arrives is dropped and counted (`%s health`); resume with `%s ingest resume`.\n", brand.BinaryName, brand.BinaryName)
		}
		return nil
	case "pause", "resume":
		v := map[string]string{"pause": config.IngestPaused, "resume": config.IngestOn}[args[0]]
		return c.post(out, "/api/settings", url.Values{"set.run.ingest": {v}}, false, "saved")
	}
	return usageError{ingestUsage}
}

// flagGiven reports whether a flag was passed (so --signals "" clears).
func flagGiven(c *consoleCmd, name string) bool {
	given := false
	c.fs.Visit(func(f *flag.Flag) { given = given || f.Name == name })
	return given
}
