// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/ctxgraph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// runGraph is `graph`: the Production Context Graph. With --engine it asks the running engine, which knows
// production too; without, it builds the graph of the code indexes in
// --index-dir (or index files given as arguments).
func runGraph(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	engine := fs.String("engine", "", "running engine to ask (e.g. http://localhost:7600)")
	token := fs.String("token", "", "the engine's UI token")
	indexDir := fs.String("index-dir", "", "code indexes to build the graph from (without --engine)")
	focus := fs.String("focus", "", "start from this node id (e.g. svc:7, repo:acme/shop); default: the whole graph")
	depth := fs.Int("depth", 2, "steps from --focus")
	view := fs.String("view", "", "system (business areas, services, dependencies) or area (with --area)")
	areaName := fs.String("area", "", "the business area for --view area")
	areasFile := fs.String("areas", "", "an areas file renaming and grouping business areas (without --engine)")
	format := fs.String("format", "", "json, graphml or cypher (default: a summary)")
	outFile := fs.String("out", "", "write to this file instead of standard output")
	actions := fs.Bool("actions", false, "list what needs you, highest impact first (needs --engine; with --area, one business area)")
	rest, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	var body []byte
	if *actions {
		if *engine == "" {
			return usageError{"--actions asks a running engine: add --engine URL"}
		}
		q := url.Values{}
		if *areaName != "" {
			q.Set("area", *areaName)
		}
		if body, err = newEngineClient(*engine, *token).raw("/api/graph/actions?" + q.Encode()); err != nil {
			return err
		}
		if *format == "json" {
			return writeOut(*outFile, out, body)
		}
		return actionSummary(out, body)
	}
	if *engine != "" {
		q := url.Values{"format": {"json"}}
		if *format != "" {
			q.Set("format", *format)
		}
		if *focus != "" {
			q.Set("focus", *focus)
			q.Set("depth", strconv.Itoa(*depth))
		}
		if *view != "" {
			q.Set("view", *view)
			q.Set("area", *areaName)
		}
		if body, err = newEngineClient(*engine, *token).raw("/api/graph?" + q.Encode()); err != nil {
			return err
		}
		if *format == "" {
			var g ctxgraph.Graph
			if err := json.Unmarshal(body, &g); err != nil {
				return err
			}
			return summary(out, &g)
		}
	} else {
		var ixs []*indexer.Index
		if *indexDir != "" {
			cs := codestore.Open(*indexDir, nil)
			if err := cs.Reload(); err != nil {
				fmt.Fprintf(errw, "warning: %v\n", err)
			}
			for _, e := range cs.Latest() {
				ixs = append(ixs, e.Index)
			}
		}
		for _, p := range rest {
			ix, err := readIndex(p)
			if err != nil {
				return err
			}
			ixs = append(ixs, ix)
		}
		if len(ixs) == 0 {
			return usageError{"usage: graph --engine URL | --index-dir DIR | <index.json>... [--view system | --view area --area NAME] [--focus id] [--depth n] [--format json|graphml|cypher] [--out file] | --engine URL --actions [--area NAME]"}
		}
		g := ctxgraph.Build(ctxgraph.Input{Indexes: ixs, Areas: loadAreas(*areasFile)})
		switch *view {
		case "system":
			g = g.SystemMap()
		case "area":
			if g = g.AreaView(*areaName); g == nil {
				return codeError{code: exitScanError, msg: "no business area " + *areaName}
			}
		}
		if *focus != "" {
			if g = g.Focus(*focus, *depth, 1<<20); g == nil {
				return codeError{code: exitScanError, msg: "no node " + *focus}
			}
		}
		if *format == "" {
			return summary(out, g)
		}
		var b bytes.Buffer
		if err := g.Export(&b, *format); err != nil {
			return usageError{err.Error()}
		}
		body = b.Bytes()
	}
	if *outFile != "" {
		if err := os.WriteFile(*outFile, body, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote %s\n", *outFile)
		return nil
	}
	_, err = out.Write(body)
	return err
}

func summary(out io.Writer, g *ctxgraph.Graph) error {
	st := g.Stats()
	fmt.Fprintf(out, "%d nodes, %d connections\n", st.Nodes, st.Edges)
	if areas, _ := g.Areas(); len(areas) > 0 && st.ByType[ctxgraph.AreaNode] == 0 {
		var names []string
		for _, a := range ctxgraph.SortedAreas(areas) {
			names = append(names, a.Name+" ("+a.Kind+")")
		}
		fmt.Fprintf(out, "business areas: %s\n", strings.Join(names, ", "))
	}
	for _, t := range []string{ctxgraph.Repo, ctxgraph.File, ctxgraph.Function, ctxgraph.Service, ctxgraph.Endpoint, ctxgraph.Dependency, ctxgraph.Finding, ctxgraph.Fix} {
		if n := st.ByType[t]; n > 0 {
			fmt.Fprintf(out, "  %-11s %d\n", t, n)
		}
	}
	if st.Services > 0 {
		fmt.Fprintf(out, "services linked to code: %d of %d; endpoints linked to functions: %d of %d\n", st.ServicesLinked, st.Services, st.EndpointsLinked, st.Endpoints)
	}
	if len(g.MoreRepos) > 0 {
		fmt.Fprintf(out, "showing %d repositories; %d more are in the paid graph (unlock with "+brand.DisplayName+" cloud)\n", len(g.Repos), len(g.MoreRepos))
	}
	fmt.Fprintln(out, "export with --format json|graphml|cypher")
	return nil
}

// actionSummary prints the "Needs you" list, one line per action.
func actionSummary(out io.Writer, body []byte) error {
	var v struct {
		Total   int `json:"total"`
		Actions []struct {
			LaneLabel string `json:"lane_label"`
			Title     string `json:"title"`
			Detail    string `json:"detail"`
			Button    string `json:"button"`
			Href      string `json:"href"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return err
	}
	if v.Total == 0 {
		_, err := fmt.Fprintln(out, "Nothing needs you right now.")
		return err
	}
	fmt.Fprintf(out, "Needs you: %d (highest impact first)\n", v.Total)
	for i, a := range v.Actions {
		fmt.Fprintf(out, "%2d. [%s] %s\n    %s · %s %s\n", i+1, a.LaneLabel, a.Title, a.Detail, strings.TrimSpace(strings.TrimRight(a.Button, " →↗")), a.Href)
	}
	return nil
}

// writeOut writes body to file, or to out when file is empty.
func writeOut(file string, out io.Writer, body []byte) error {
	if file != "" {
		if err := os.WriteFile(file, body, 0o644); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "wrote %s\n", file)
		return err
	}
	_, err := out.Write(body)
	return err
}
