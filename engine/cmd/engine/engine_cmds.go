package main

// Terminal views of what the console shows from a running engine, so every
// page has a command: `health` (Setup health) and `runtime` (Runtime).

import (
	"flag"
	"fmt"
	"io"
	"os"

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
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	var resp struct {
		Services []graph.ServiceSummary `json:"services"`
	}
	if err := newEngineClient(*engine, "").get("/api/runtime/services", &resp); err != nil {
		return err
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
