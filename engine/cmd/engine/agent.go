package main

// `memory` and `digest`: what model assist remembers locally, and a summary
// of its work over a period (CLAUDE.md §6.4d). Neither command calls a model.

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// agentConfig applies the config's data folder (unless --data-dir was given)
// and returns the memory retention.
func agentConfig(fs *flag.FlagSet, cfgPath string, errw io.Writer) (int, error) {
	cfg, err := loadConfig(cfgPath, false, errw)
	if err != nil || cfg == nil {
		return agentmem.DefaultDays, err
	}
	if cfg.DataDir != "" {
		if err := config.Overlay(fs, cfg.File, []config.Setting{{Flag: "data-dir", Value: cfg.DataDir}}); err != nil {
			return 0, err
		}
	}
	if cfg.LLM.MemoryDays > 0 {
		return cfg.LLM.MemoryDays, nil
	}
	return agentmem.DefaultDays, nil
}

func runMemory(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		return usageError{fmt.Sprintf("usage: %s memory show [--json] [-n N] | %s memory stats [--json] | %s memory reset [--yes]", brand.BinaryName, brand.BinaryName, brand.BinaryName)}
	}
	fs := flag.NewFlagSet("memory "+args[0], flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	asJSON := fs.Bool("json", false, "print entries as JSON lines")
	n := fs.Int("n", 20, "how many recent entries to show")
	yes := fs.Bool("yes", false, "reset without asking")
	if _, err := parseAnywhere(fs, args[1:]); err != nil {
		return err
	}
	days, err := agentConfig(fs, *cf, errw)
	if err != nil {
		return err
	}
	mem := agentmem.Open(ef.dir(), days)
	switch args[0] {
	case "stats":
		return memoryStats(mem, *asJSON, out)
	case "show":
		if err := mem.Prune(); err != nil {
			fmt.Fprintf(errw, "warning: %v\n", err)
		}
		es, err := mem.Load()
		if err != nil {
			return err
		}
		recent := agentmem.NewIndex(es).Recent(*n)
		if *asJSON {
			enc := json.NewEncoder(out)
			for _, e := range recent {
				_ = enc.Encode(e)
			}
			return nil
		}
		fmt.Fprintf(out, "%s: %d entries\n", mem.Path(), len(es))
		for _, e := range recent {
			fmt.Fprintf(out, "%s  %-10s %s\n", e.At.Format("2006-01-02 15:04"), e.Kind, describeEntry(e))
		}
		return nil
	case "reset":
		if !*yes {
			return codeError{code: exitScanError, msg: fmt.Sprintf("this deletes %s (verdicts, drafts and suggestions kept locally); run again with --yes", mem.Path())}
		}
		if err := mem.Reset(); err != nil {
			return err
		}
		fmt.Fprintf(out, "agent memory deleted (%s)\n", mem.Path())
		return nil
	}
	return usageError{fmt.Sprintf("unknown memory command %q; use show or reset", args[0])}
}

func describeEntry(e agentmem.Entry) string {
	switch e.Kind {
	case agentmem.KindRun:
		if r := e.Run; r != nil {
			return fmt.Sprintf("%s run: %d confirmed, %d doubted, %d drafted, %d new patterns, %d requests", e.Mode, r.Confirmed, r.Doubted, r.FixesDrafted, r.NewPatterns, r.Requests)
		}
	case agentmem.KindSuggestion:
		s := fmt.Sprintf("%s %s:%d %q", e.FindingID, e.File, e.Line, e.Title)
		if e.Shadow {
			s += " (shadow)"
		}
		return s
	}
	s := fmt.Sprintf("%s %s %s:%d", e.FindingID, e.CheckID, e.File, e.Line)
	if e.Verdict != "" {
		s += " " + e.Verdict
	}
	if e.DraftOK {
		s += " · " + e.FixSource + " verified"
	}
	return s
}

// allReactions reads every Accept and Reject recorded locally (by the CLI)
// and, when a running engine's store is in the data folder, by the UI.
func allReactions(ef engineFlags) []agentmem.Reaction {
	var out []agentmem.Reaction
	if f, err := os.Open(reactionsFile(ef)); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var r graph.Reaction
			if json.Unmarshal(sc.Bytes(), &r) == nil && r.FindingID != "" {
				out = append(out, agentmem.Reaction{FindingID: r.FindingID, CheckID: r.CheckID, Reaction: r.Reaction, Reason: r.Reason, At: r.At})
			}
		}
		f.Close()
	}
	db := filepath.Join(ef.dir(), "graph", "graph.db")
	if _, err := os.Stat(db); err == nil {
		if st, err := graph.Open(db); err == nil {
			if m, err := st.LatestReactions(); err == nil {
				for _, r := range m {
					out = append(out, agentmem.Reaction{FindingID: r.FindingID, CheckID: r.CheckID, Reaction: r.Reaction, Reason: r.Reason, At: r.At})
				}
			}
			st.Close()
		}
	}
	return out
}

// parseSince reads "7d", "24h" or a date.
func parseSince(s string, now time.Time) (time.Time, error) {
	if strings.HasSuffix(s, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && n >= 0 {
			return now.AddDate(0, 0, -n), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	return time.Time{}, errors.New("--since takes a duration like 7d or 24h, or a date like 2026-11-01")
}

func runDigest(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("digest", flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	since := fs.String("since", "7d", "period to summarise: 7d, 24h or a date")
	asJSON := fs.Bool("json", false, "print the digest as JSON")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	days, err := agentConfig(fs, *cf, errw)
	if err != nil {
		return err
	}
	now := time.Now()
	from, err := parseSince(*since, now)
	if err != nil {
		return usageError{err.Error()}
	}
	es, err := agentmem.Open(ef.dir(), days).Load()
	if err != nil {
		return err
	}
	d := agentmem.BuildDigest(es, allReactions(ef), from, now)
	if *asJSON {
		return writeJSONOut(out, d)
	}
	d.Text(out)
	return nil
}
