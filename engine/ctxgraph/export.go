// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ctxgraph

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Formats for Export.
var Formats = []string{"json", "graphml", "cypher"}

// Export writes the graph as JSON, GraphML (for Gephi, yEd, Cytoscape) or
// Cypher statements (to load into your own Neo4j).
func (g *Graph) Export(w io.Writer, format string) error {
	switch format {
	case "", "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(g)
	case "graphml":
		return g.graphML(w)
	case "cypher":
		return g.cypher(w)
	}
	return fmt.Errorf("unknown format %q (want %s)", format, strings.Join(Formats, ", "))
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (g *Graph) graphML(w io.Writer) error {
	fmt.Fprintln(w, `<?xml version="1.0" encoding="UTF-8"?>`)
	fmt.Fprintln(w, `<graphml xmlns="http://graphml.graphdrawing.org/xmlns">`)
	for _, k := range []string{"type", "label", "sub", "repo", "severity"} {
		fmt.Fprintf(w, `  <key id="%s" for="node" attr.name="%s" attr.type="string"/>`+"\n", k, k)
	}
	fmt.Fprintln(w, `  <key id="etype" for="edge" attr.name="type" attr.type="string"/>`)
	fmt.Fprintln(w, `  <graph id="production-context" edgedefault="directed">`)
	for _, n := range g.Nodes {
		fmt.Fprintf(w, `    <node id="%s"><data key="type">%s</data><data key="label">%s</data><data key="sub">%s</data><data key="repo">%s</data><data key="severity">%s</data></node>`+"\n",
			esc(n.ID), esc(n.Type), esc(n.Label), esc(n.Sub), esc(n.Repo), esc(n.Severity))
	}
	for i, e := range g.Edges {
		fmt.Fprintf(w, `    <edge id="e%d" source="%s" target="%s"><data key="etype">%s</data></edge>`+"\n", i, esc(e.From), esc(e.To), esc(e.Type))
	}
	fmt.Fprintln(w, `  </graph>`)
	_, err := fmt.Fprintln(w, `</graphml>`)
	return err
}

// label maps a node type to a Neo4j label.
var neoLabel = map[string]string{Repo: "Repository", File: "File", Function: "Function", Service: "Service",
	Endpoint: "Endpoint", Dependency: "Dependency", Finding: "Finding", Fix: "Fix"}

func cq(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func (g *Graph) cypher(w io.Writer) error {
	fmt.Fprintln(w, "// Production Context Graph, exported by the engine. Load with cypher-shell.")
	for _, l := range sortedLabels() {
		fmt.Fprintf(w, "CREATE CONSTRAINT IF NOT EXISTS FOR (n:%s) REQUIRE n.id IS UNIQUE;\n", l)
	}
	for _, n := range g.Nodes {
		fmt.Fprintf(w, "MERGE (n:%s {id: %s}) SET n.label = %s, n.sub = %s, n.repo = %s, n.severity = %s;\n",
			neoLabel[n.Type], cq(n.ID), cq(n.Label), cq(n.Sub), cq(n.Repo), cq(n.Severity))
	}
	byID := map[string]string{}
	for _, n := range g.Nodes {
		byID[n.ID] = neoLabel[n.Type]
	}
	for _, e := range g.Edges {
		_, err := fmt.Fprintf(w, "MATCH (a:%s {id: %s}), (b:%s {id: %s}) MERGE (a)-[:%s]->(b);\n", byID[e.From], cq(e.From), byID[e.To], cq(e.To), e.Type)
		if err != nil {
			return err
		}
	}
	return nil
}

func sortedLabels() []string {
	var out []string
	for _, l := range neoLabel {
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}
