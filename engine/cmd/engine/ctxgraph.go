// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/ctxgraph"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/graph"
	"gopkg.in/yaml.v3"
)

// graphSource builds the free Production Context Graph from what the
// running engine holds, and keeps it for a short while so the console's
// pages do not rebuild it on every request.
type graphSource struct {
	code *codestore.Store
	view *runtimeView
	recs *book.Book
	prs  *fixpr.Store
	ttl  time.Duration
	// areasFile renames and groups business areas (<data-dir>/areas.yaml).
	areasFile string

	mu    sync.Mutex
	at    time.Time
	cache *ctxgraph.Graph
}

func (s *graphSource) Graph() *ctxgraph.Graph {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache != nil && time.Since(s.at) < s.ttl {
		return s.cache
	}
	in := ctxgraph.Input{Areas: loadAreas(s.areasFile)}
	if s.code != nil {
		for _, e := range s.code.Latest() {
			if e != nil && e.Index != nil {
				in.Indexes = append(in.Indexes, e.Index)
			}
		}
	}
	if s.view != nil {
		if svcs, err := s.view.Services(); err == nil {
			in.Services = svcs
		}
		in.Detail = func(id int64) *graph.ServiceDetail {
			d, err := s.view.Service(id)
			if err != nil {
				return nil
			}
			return d
		}
	}
	if s.recs != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if items, err := s.recs.List(ctx, book.Filter{View: "open"}); err == nil {
			for _, it := range items {
				in.Findings = append(in.Findings, it.Finding)
			}
		}
		cancel()
	}
	if s.prs != nil {
		in.PRs, _ = s.prs.List()
	}
	s.cache, s.at = ctxgraph.Build(in), time.Now()
	return s.cache
}

// loadAreas reads an areas file:
//
//	areas:
//	  Payments: ["/checkout", "payments/", "billing"]
//
// A pattern is an endpoint path prefix ("/checkout"), a folder ("payments/")
// or the name of an automatic area ("billing"). A missing or broken file
// means no overrides.
func loadAreas(path string) ctxgraph.Overrides {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var f struct {
		Areas map[string][]string `yaml:"areas"`
	}
	if yaml.Unmarshal(b, &f) != nil {
		return nil
	}
	return ctxgraph.Overrides(f.Areas)
}
