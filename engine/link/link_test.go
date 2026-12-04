// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package link

import (
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/python"
	"github.com/tomosuai/tomosu/engine/redact"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

const app = `import logging
from fastapi import FastAPI

app = FastAPI()
log = logging.getLogger(__name__)


@app.post("/checkout/{order_id}")
async def checkout(order_id: int):
    log.info("charging order %s for %s", order_id, "x")
    return charge(order_id)


def charge(order_id):
    try:
        return do_charge(order_id)
    except Exception:
        log.error("payment provider failed for order %d after %d attempts", order_id, 3)
        raise


@app.get("/health")
def health():
    return {"ok": True}
`

const other = `def charge(x):
    return x
`

func view(t *testing.T) *View {
	t.Helper()
	ix := python.New()
	defer ix.Close()
	f1, _ := ix.Index("shop/app.py", []byte(app))
	f2, _ := ix.Index("billing/app.py", []byte(other))
	return NewView(&indexer.Index{Repo: "github.com/acme/shop", Commit: "abc123", Files: []indexer.File{f1, f2}})
}

func TestRoute(t *testing.T) {
	v := view(t)
	l, ok := v.ForRoute("post", "/checkout/{order_id}")
	if !ok || l.File != "shop/app.py" || l.Line != 9 || l.Symbol != "checkout" || l.Method != HTTPRoute || l.Confidence != 0.9 {
		t.Fatalf("%+v %v", l, ok)
	}
	if _, ok := v.ForRoute("GET", "/checkout/{order_id}"); ok {
		t.Error("wrong method must not link")
	}
}

func TestCodeAttributesAndPathSuffix(t *testing.T) {
	v := view(t)
	l, ok := v.ForCode(telemetry.CodeRef{File: "/srv/app/shop/app.py", Line: 16}, CodeAttributes)
	if !ok || l.Symbol != "charge" || l.Confidence != 0.95 {
		t.Fatalf("%+v %v", l, ok)
	}
	// Basename alone is ambiguous (two app.py files): refuse.
	if l, ok := v.ForCode(telemetry.CodeRef{File: "/x/app.py", Line: 2}, CodeAttributes); ok {
		t.Errorf("ambiguous file linked: %+v", l)
	}
	// Function name alone is ambiguous too (charge exists twice).
	if _, ok := v.ForCode(telemetry.CodeRef{Function: "charge"}, CodeAttributes); ok {
		t.Error("ambiguous function linked")
	}
	if l, ok := v.ForCode(telemetry.CodeRef{Function: "health"}, CodeAttributes); !ok || l.Line != 23 {
		t.Errorf("unique function: %+v", l)
	}
}

func TestStackFramesSkipLibraries(t *testing.T) {
	v := view(t)
	frames := []telemetry.Frame{
		{File: "/usr/lib/python3.12/site-packages/starlette/routing.py", Line: 74, Function: "app"},
		{File: "/app/shop/app.py", Line: 11, Function: "checkout"},
		{File: "/app/shop/app.py", Line: 16, Function: "charge"},
		{File: "/usr/lib/python3.12/site-packages/requests/api.py", Line: 115, Function: "post"},
	}
	l, ok := v.ForFrames(frames)
	if !ok || l.Symbol != "charge" || l.Method != StackTrace {
		t.Fatalf("%+v", l)
	}
}

func TestLogTemplate(t *testing.T) {
	v := view(t)
	l, ok := v.ForLogTemplate(redact.Template("payment provider failed for order 8812 after 3 attempts"))
	if !ok || l.Line != 18 || l.Symbol != "charge" || l.Confidence != 0.6 {
		t.Fatalf("%+v %v", l, ok)
	}
	if _, ok := v.ForLogTemplate(redact.Template("something unrelated happened 3 times")); ok {
		t.Error("unrelated message linked")
	}
}
