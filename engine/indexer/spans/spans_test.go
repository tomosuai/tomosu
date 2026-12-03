// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package spans_test

import (
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
	_ "github.com/tomosuai/tomosu/engine/indexer/golang"
	_ "github.com/tomosuai/tomosu/engine/indexer/javascript"
	_ "github.com/tomosuai/tomosu/engine/indexer/python"
	_ "github.com/tomosuai/tomosu/engine/indexer/rust"
)

// inSpan maps a call name to its in_span fact.
func inSpan(t *testing.T, lang, path, src string) (map[string]bool, map[string]bool) {
	t.Helper()
	ix, err := indexer.New(lang)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	f, err := ix.Index(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	calls, fns := map[string]bool{}, map[string]bool{}
	for _, s := range f.Sites {
		switch s.Kind {
		case indexer.SiteCall:
			calls[s.Facts["name"].(string)] = s.Facts["in_span"].(bool)
		case indexer.SiteFunction:
			fns[s.Facts["name"].(string)] = s.Facts["traced"].(bool)
		}
	}
	return calls, fns
}

func TestPython(t *testing.T) {
	calls, fns := inSpan(t, "python", "svc/a.py", `
from opentelemetry import trace

tracer = trace.get_tracer(__name__)


def handle(client):
    with tracer.start_as_current_span("summarize"):
        inside(client)
    outside(client)


@tracer.start_as_current_span("job")
def job(client):
    decorated(client)
`)
	if !calls["inside"] || calls["outside"] || !calls["decorated"] {
		t.Errorf("python in_span: %v", calls)
	}
	if !fns["job"] || fns["handle"] {
		t.Errorf("python traced: %v", fns)
	}
}

func TestJavaScript(t *testing.T) {
	calls, _ := inSpan(t, "javascript", "src/a.js", `
import { trace } from "@opentelemetry/api";
const tracer = trace.getTracer("app");

export async function handle(client) {
  await tracer.startActiveSpan("summarize", async (span) => {
    await inside(client);
    span.end();
  });
  await outside(client);
}
`)
	if !calls["inside"] || calls["outside"] {
		t.Errorf("js in_span: %v", calls)
	}
}

func TestGo(t *testing.T) {
	calls, _ := inSpan(t, "go", "svc/a.go", `package svc

import "context"

func Handle(ctx context.Context) {
	before(ctx)
	ctx, span := tracer.Start(ctx, "handle")
	defer span.End()
	after(ctx)
}
`)
	if calls["before"] || !calls["after"] {
		t.Errorf("go in_span: %v", calls)
	}
}

func TestRust(t *testing.T) {
	calls, fns := inSpan(t, "rust", "src/lib.rs", `
#[tracing::instrument(skip(client))]
async fn handle(client: &Client) {
    inside(client).await;
}

async fn plain(client: &Client) {
    outside(client).await;
}
`)
	if !calls["inside"] || calls["outside"] || !fns["handle"] || fns["plain"] {
		t.Errorf("rust: calls %v fns %v", calls, fns)
	}
}

func facts(t *testing.T, lang, path, src string) map[string]map[string]any {
	t.Helper()
	ix, _ := indexer.New(lang)
	defer ix.Close()
	f, err := ix.Index(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, s := range f.Sites {
		if s.Kind == indexer.SiteCall {
			out[s.Facts["name"].(string)] = s.Facts
		}
	}
	return out
}

func TestLocksAndTransactions(t *testing.T) {
	py := facts(t, "python", "svc/a.py", `
import threading
from django.db import transaction

lock = threading.Lock()


async def handle(client):
    with lock:
        held(client)
    free(client)
    with transaction.atomic():
        intx(client)
    async with alock:
        asynclocked(client)
`)
	if py["held"]["in_lock"] != true || py["free"]["in_lock"] != false || py["asynclocked"]["in_lock"] != false {
		t.Errorf("python in_lock: held %v free %v async %v", py["held"]["in_lock"], py["free"]["in_lock"], py["asynclocked"]["in_lock"])
	}
	if py["intx"]["in_transaction"] != true || py["intx"]["in_lock"] != false || py["held"]["in_transaction"] != false {
		t.Errorf("python in_transaction: %v %v", py["intx"], py["held"]["in_transaction"])
	}
	g := facts(t, "go", "svc/a.go", `package svc

func (s *Store) Put(k string) {
	before()
	s.mu.Lock()
	held()
	s.mu.Unlock()
	after()
}

func (s *Store) Get(k string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	deferred()
}
`)
	if g["before"]["in_lock"] != false || g["held"]["in_lock"] != true || g["after"]["in_lock"] != false || g["deferred"]["in_lock"] != true {
		t.Errorf("go in_lock: before %v held %v after %v deferred %v", g["before"]["in_lock"], g["held"]["in_lock"], g["after"]["in_lock"], g["deferred"]["in_lock"])
	}
}
