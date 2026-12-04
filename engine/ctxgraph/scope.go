// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ctxgraph

import "strings"

// RepoScope is the part of the graph that belongs to one repository: its
// files and functions, the services that run it, the endpoints they serve or
// its functions handle, what those services call, and the findings and fixes
// on any of them. Areas, the system map and area views work on it as on the
// whole graph. An unknown repository returns the graph unchanged.
func (g *Graph) RepoScope(id string) *Graph {
	if g == nil || id == "" || g.Node(id) == nil {
		return g
	}
	name := strings.TrimPrefix(id, "repo:")
	keep := map[string]bool{id: true}
	for _, n := range g.Nodes {
		if (n.Type == File && strings.HasPrefix(n.ID, "file:"+name+":")) || (n.Type == Function && strings.HasPrefix(n.ID, "fn:"+name+":")) {
			keep[n.ID] = true
		}
	}
	services := map[string]bool{}
	for _, e := range g.Edges {
		if e.Type == Runs && e.To == id {
			keep[e.From], services[e.From] = true, true
		}
	}
	for _, e := range g.Edges {
		switch {
		case e.Type == HandledBy && keep[e.To]: // endpoint -> one of its functions
			keep[e.From] = true
		case e.Type == Serves && services[e.From]:
			keep[e.To] = true
		case e.Type == Calls && services[e.From]: // what its services call
			keep[e.To] = true
		}
	}
	for _, e := range g.Edges {
		if (e.Type == FoundIn || e.Type == FiredOn) && keep[e.To] {
			keep[e.From] = true
		}
	}
	for _, e := range g.Edges {
		if e.Type == FixedBy && keep[e.From] {
			keep[e.To] = true
		}
	}
	out := &Graph{Repos: g.Repos, MoreRepos: g.MoreRepos, Locked: g.Locked, overrides: g.overrides}
	for _, n := range g.Nodes {
		if keep[n.ID] {
			out.add(n)
		}
	}
	for _, e := range g.Edges {
		if keep[e.From] && keep[e.To] {
			out.Edges = append(out.Edges, e)
		}
	}
	return out
}

// RepoOf is the repository a node belongs to in this graph, "" when none
// (a service that runs no indexed code, a dependency).
func (g *Graph) RepoOf(id string) string {
	for _, n := range g.Nodes {
		if n.Type != Repo {
			continue
		}
		if n.ID == id {
			return n.ID
		}
	}
	for _, n := range g.Nodes {
		if n.Type == Repo && g.RepoScope(n.ID).Node(id) != nil {
			return n.ID
		}
	}
	return ""
}
