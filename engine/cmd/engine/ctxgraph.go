package main

import (
	"context"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/ctxgraph"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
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
	in := ctxgraph.Input{}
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

// codeOnlyGraph is the graph of code indexes alone, for `graph` without a
// running engine.
func codeOnlyGraph(ixs []*indexer.Index, fs []finding.Finding) *ctxgraph.Graph {
	return ctxgraph.Build(ctxgraph.Input{Indexes: ixs, Findings: fs})
}
