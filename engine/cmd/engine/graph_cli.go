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
	format := fs.String("format", "", "json, graphml or cypher (default: a summary)")
	outFile := fs.String("out", "", "write to this file instead of standard output")
	rest, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	var body []byte
	if *engine != "" {
		q := url.Values{"format": {"json"}}
		if *format != "" {
			q.Set("format", *format)
		}
		if *focus != "" {
			q.Set("focus", *focus)
			q.Set("depth", strconv.Itoa(*depth))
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
			return usageError{"usage: graph --engine URL | --index-dir DIR | <index.json>... [--focus id] [--depth n] [--format json|graphml|cypher] [--out file]"}
		}
		g := codeOnlyGraph(ixs, nil)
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
