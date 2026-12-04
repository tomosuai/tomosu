// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// `purge`: delete stored data on request, instead of waiting for it to age
// out. It always shows what it would delete first; --yes deletes.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/ui"
)

// purgeData counts (apply false) or deletes (apply true) what req names
// under dataDir. A store that does not exist yet holds nothing to purge.
func purgeData(dataDir string, req ui.PurgeRequest, apply bool) ([]ui.PurgeLine, error) {
	var out []ui.PurgeLine
	var errs error
	if req.Runtime {
		path := filepath.Join(dataDir, "graph", "graph.db")
		if _, err := os.Stat(path); err == nil {
			st, err := graph.Open(path)
			if err != nil {
				errs = errors.Join(errs, fmt.Errorf("runtime data: %w", err))
			} else {
				cs, err := st.Purge(req.Service, req.Before, apply)
				st.Close()
				errs = errors.Join(errs, err)
				for _, c := range cs {
					out = append(out, ui.PurgeLine{Store: "runtime", What: c.What, Rows: c.Rows})
				}
			}
		} else {
			out = append(out, ui.PurgeLine{Store: "runtime", What: "telemetry (no runtime data yet)"})
		}
	}
	if req.Memory {
		n, err := agentmem.Open(dataDir, 0).Purge(req.Before, apply)
		errs = errors.Join(errs, err)
		out = append(out, ui.PurgeLine{Store: "memory", What: brand.DisplayName + " Agent memory entries", Rows: n})
	}
	if req.Events {
		st, err := events.Open(dataDir, 0)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("operations log: %w", err))
		} else {
			n, err := st.Purge(req.Before, apply)
			st.Close()
			errs = errors.Join(errs, err)
			out = append(out, ui.PurgeLine{Store: "events", What: "operations log events (dashboard and audit history)", Rows: n})
		}
	}
	return out, errs
}

// purgeView is the console's handle on purgeData.
type purgeView struct{ dataDir string }

func (p purgeView) Purge(req ui.PurgeRequest, apply bool) ([]ui.PurgeLine, error) {
	return purgeData(p.dataDir, req, apply)
}

func runPurge(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("purge", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	runtime := fs.Bool("runtime", false, "stored OpenTelemetry data: spans, per-minute aggregates, exception and log templates")
	memory := fs.Bool("memory", false, brand.DisplayName+" Agent memory")
	evs := fs.Bool("events", false, "the operations log behind the dashboard and the audit history")
	all := fs.Bool("all", false, "all of the above")
	service := fs.String("service", "", "with --runtime: only this service (every environment)")
	before := fs.String("before", "", "only data older than this: a duration like 7d or 24h, or a date like 2026-11-01 (default: everything)")
	yes := fs.Bool("yes", false, "delete; without it, only show what would be deleted")
	asJSON := fs.Bool("json", false, "print as JSON")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if _, err := agentConfig(fs, *cf, errw); err != nil {
		return err
	}
	req := ui.PurgeRequest{Runtime: *runtime || *all, Memory: *memory || *all, Events: *evs || *all, Service: strings.TrimSpace(*service)}
	if !req.Runtime && !req.Memory && !req.Events {
		return usageError{fmt.Sprintf("usage: %s purge --runtime|--memory|--events|--all [--service NAME] [--before 7d|DATE] [--yes] [--json]", brand.BinaryName)}
	}
	if req.Service != "" && !req.Runtime {
		return usageError{"--service applies to --runtime"}
	}
	if *before != "" {
		t, err := parseSince(*before, time.Now())
		if err != nil {
			return usageError{strings.Replace(err.Error(), "--since", "--before", 1)}
		}
		req.Before = t
	}
	lines, err := purgeData(ef.dir(), req, *yes)
	if *yes && err == nil {
		logPurge(ef.dir(), req, lines, "cli")
	}
	if *asJSON {
		_ = json.NewEncoder(out).Encode(map[string]any{"deleted": *yes, "lines": lines})
		return err
	}
	verb := "Would delete"
	if *yes {
		verb = "Deleted"
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintf(tw, "%s\tROWS\tWHAT\n", strings.ToUpper(verb))
	for _, l := range lines {
		fmt.Fprintf(tw, "%s\t%d\t%s\n", l.Store, l.Rows, l.What)
	}
	tw.Flush()
	if !*yes && err == nil {
		fmt.Fprintf(out, "\nNothing was deleted. Run again with --yes to delete.\n")
	}
	return err
}

// logPurge records a purge in the operations log, so the audit history
// shows who deleted what and when (after an events purge it is the first
// event left).
func logPurge(dataDir string, req ui.PurgeRequest, lines []ui.PurgeLine, actor string) {
	st, err := events.Open(dataDir, 0)
	if err != nil {
		return
	}
	defer st.Close()
	var what []string
	var rows int64
	for _, l := range lines {
		rows += l.Rows
		what = appendOnce(what, l.Store)
	}
	data := map[string]any{"stores": what, "rows": rows}
	if req.Service != "" {
		data["service"] = req.Service
	}
	if !req.Before.IsZero() {
		data["before"] = req.Before.UTC().Format(time.RFC3339)
	}
	_ = st.Add(events.Event{Kind: events.KindSetting, Label: "data purged", Actor: actor, Source: "purge",
		Detail: "deleted " + strings.Join(what, ", "), Count: int(rows), Data: data})
}

func appendOnce(xs []string, x string) []string {
	for _, y := range xs {
		if y == x {
			return xs
		}
	}
	return append(xs, x)
}
