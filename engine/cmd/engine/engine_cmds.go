// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Terminal views of what the console shows from a running engine, so every
// page has a command: `health` (Setup health) and `runtime` (Runtime).

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/ui"
)

func defaultEngine() string {
	return firstNonEmpty(os.Getenv(brand.Env("ENGINE")), "http://127.0.0.1:7600")
}

func runHealth(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	engine := fs.String("engine", defaultEngine(), "running engine (env "+brand.Env("ENGINE")+")")
	asJSON := fs.Bool("json", false, "print as JSON")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	var resp struct {
		Checks []ui.HealthCheck `json:"checks"`
	}
	if err := newEngineClient(*engine, "").get("/api/health", &resp); err != nil {
		return err
	}
	if *asJSON {
		return writeJSONOut(out, resp)
	}
	bad := 0
	for _, c := range resp.Checks {
		mark := "✓"
		switch c.Status {
		case "warn":
			mark = "!"
		case "bad":
			mark, bad = "✗", bad+1
		}
		fmt.Fprintf(out, "%s %-28s %s\n", mark, c.Name, c.Detail)
		if c.Status != "ok" && c.Fix != "" {
			fmt.Fprintf(out, "  fix: %s\n", c.Fix)
		}
	}
	if bad > 0 {
		return codeError{code: exitScanError, msg: fmt.Sprintf("%d setup problem(s)", bad)}
	}
	return nil
}

func runRuntime(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("runtime", flag.ContinueOnError)
	engine := fs.String("engine", defaultEngine(), "running engine (env "+brand.Env("ENGINE")+")")
	asJSON := fs.Bool("json", false, "print as JSON")
	pdf := fs.String("pdf", "", "write the runtime report of one service (--service) as a PDF to this file")
	service := fs.String("service", "", "the service for --pdf: its name, its full key (env / name) or its id")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	var resp struct {
		Services []graph.ServiceSummary `json:"services"`
	}
	c := newEngineClient(*engine, "")
	if err := c.get("/api/runtime/services", &resp); err != nil {
		return err
	}
	if *pdf != "" {
		return writeRuntimePDF(c, resp.Services, *service, *pdf, out)
	}
	if *asJSON {
		return writeJSONOut(out, resp)
	}
	if len(resp.Services) == 0 {
		fmt.Fprintln(out, "No services seen yet: point an OpenTelemetry Collector at the engine.")
		return nil
	}
	fmt.Fprintf(out, "%-24s %-12s %9s %8s %8s %9s\n", "service", "env", "requests", "errors", "p95 ms", "endpoints")
	for _, s := range resp.Services {
		fmt.Fprintf(out, "%-24s %-12s %9d %8d %8.0f %9d\n", s.Name, s.Env, s.Requests, s.Errors, s.P95Ms, s.Endpoints)
	}
	return nil
}

// writeRuntimePDF writes `runtime --pdf`: the same report as the Report
// column on the console's Runtime page, for one service.
func writeRuntimePDF(c *engineClient, svcs []graph.ServiceSummary, want, file string, out io.Writer) error {
	if want == "" {
		return usageError{"usage: runtime --pdf <file> --service <name|env / name|id>"}
	}
	var match []graph.ServiceSummary
	for _, s := range svcs {
		if s.Name == want || s.ServiceKeyString() == want || strconv.FormatInt(s.ID, 10) == want {
			match = append(match, s)
		}
	}
	switch len(match) {
	case 0:
		return fmt.Errorf("no service %q seen in production (see `runtime` for the list)", want)
	case 1:
	default:
		var keys []string
		for _, s := range match {
			keys = append(keys, s.ServiceKeyString())
		}
		return fmt.Errorf("%q matches %d services; name one by its full key: %s", want, len(match), strings.Join(keys, "; "))
	}
	b, err := c.raw("/runtime/report?download=1&service=" + strconv.FormatInt(match[0].ID, 10))
	if err != nil {
		return err
	}
	if err := os.WriteFile(file, b, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "runtime report for %s written to %s (%d bytes)\n", match[0].ServiceKeyString(), file, len(b))
	return nil
}

// unlock-link: a fresh one-time link that opens a running engine's console
// ready to make changes (needs the start-up key).
func runUnlockLink(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("unlock-link", flag.ContinueOnError)
	engine := fs.String("engine", defaultEngine(), "running engine (env "+brand.Env("ENGINE")+")")
	token := fs.String("token", "", "the start-up key (env "+brand.Env("UI_TOKEN")+")")
	open := fs.Bool("open", false, "open it in this computer's browser")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	var resp struct {
		Path    string `json:"path"`
		Minutes int    `json:"expires_in_minutes"`
	}
	if err := newEngineClient(*engine, firstNonEmpty(*token, os.Getenv(brand.Env("UI_TOKEN")))).post("/api/unlock-link", nil, &resp); err != nil {
		return err
	}
	link := strings.TrimRight(*engine, "/") + resp.Path
	fmt.Fprintf(out, "%s\n(one use, %d minutes)\n", link, resp.Minutes)
	if *open {
		browserOpener(link)
	}
	return nil
}
