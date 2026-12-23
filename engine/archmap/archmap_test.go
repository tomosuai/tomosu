// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package archmap_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/premerge"
)

var shop = map[string]string{
	"backend/server.py": `from fastapi import FastAPI, APIRouter
from motor.motor_asyncio import AsyncIOMotorClient
import shutil
client = AsyncIOMotorClient("mongodb://secret-host/x")
db = client["x"]
app = FastAPI()
r = APIRouter(prefix="/api")

def save(f):
    with open("x", "wb") as o:
        shutil.copyfileobj(f, o)

@r.post("/homework/upload")
async def upload(f):
    if await db.homework.find_one({"a": 1}):
        return
    save(f)

@r.get("/auth/me")
async def me():
    return await db.users.find_one({"a": 1})
`,
	"backend/tests/test_api.py": "import requests\ndef test_a():\n    requests.get('http://localhost/api/auth/me')\n",
	"frontend/craco.config.js": `const setup = require('./plugins/dev-server');
const shared = require('./plugins/shared');
module.exports = { devServer: setup, shared };
`,
	// Looks like a server, but only the build loads it.
	"frontend/plugins/dev-server.js": `const express = require('express');
module.exports = function (c) { const app = express(); app.get('/x', (q, s) => s.send('')); return c; };
`,
	// Loaded by the build and by the app: it runs in production.
	"frontend/plugins/shared.js": "export const fmt = (x) => String(x);\n",
	"dev/gen.py":                 "import requests\ndef gen():\n    requests.get('http://localhost')\n",
	"frontend/src/api.js": `import axios from 'axios';
const API = process.env.URL;
export const send = (d) => axios.post(` + "`${API}/api/homework/upload`" + `, d);
`,
	"frontend/src/App.js": "import React from 'react';\nexport default function App() { return null; }\n",
	"frontend/src/components/student/Dialog.js": `import React from 'react';
import { send } from '../../api';
import { fmt } from '../../../plugins/shared';
export default function Dialog() { const go = () => send(fmt(1)); return go; }
`,
}

func build(t *testing.T, files map[string]string) *archmap.Map {
	t.Helper()
	dir := t.TempDir()
	for p, src := range files {
		f := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	idx, err := premerge.IndexRepo(context.Background(), dir, premerge.IndexOptions{Repo: "acme/shop", Commit: "c"})
	if err != nil {
		t.Fatal(err)
	}
	return archmap.Build(idx)
}

func edge(m *archmap.Map, from, to string) (found, inferred bool) {
	for _, e := range m.Edges {
		if m.Node(e.From).Label == from && m.Node(e.To).Label == to {
			return true, e.Inferred
		}
	}
	return false, false
}

func TestBuild(t *testing.T) {
	m := build(t, shop)
	for _, x := range []struct {
		file string
		line int
		tier string
		want string
	}{
		{"backend/server.py", 15, archmap.TierRoutes, "/homework"},
		{"backend/server.py", 9, archmap.TierRoutes, "/homework"}, // a helper only that route uses
		{"backend/server.py", 20, archmap.TierRoutes, "/auth"},
		{"backend/server.py", 6, archmap.TierEntry, "API · backend"},
		{"frontend/src/components/student/Dialog.js", 4, archmap.TierUI, "components/student"},
		{"backend/tests/test_api.py", 3, archmap.TierDelivery, "Tests"},
		{"dev/gen.py", 3, archmap.TierDelivery, "Build tools"},
		{"frontend/plugins/dev-server.js", 1, archmap.TierDelivery, "Build tools"},
		{"frontend/plugins/shared.js", 1, archmap.TierUI, "plugins"}, // production imports it
	} {
		n := m.Node(m.Place(x.file, x.line))
		if n == nil || n.Tier != x.tier || n.Label != x.want {
			t.Errorf("%s:%d is in %+v, want %s %q", x.file, x.line, n, x.tier, x.want)
		}
	}
	for _, x := range [][2]string{{"components/student", "API · backend"}, {"API · backend", "/homework"}, {"/homework", "MongoDB"}, {"/homework", "File storage"}, {"/auth", "MongoDB"}} {
		if ok, inferred := edge(m, x[0], x[1]); !ok || inferred {
			t.Errorf("%s -> %s: found %v, inferred %v", x[0], x[1], ok, inferred)
		}
	}
	if ok, _ := edge(m, "/auth", "File storage"); ok {
		t.Error("/auth does not write files")
	}
	b, _ := json.Marshal(m)
	for _, code := range []string{"secret-host", "copyfileobj", "find_one"} {
		if strings.Contains(string(b), code) {
			t.Errorf("the map must not hold code: %q", code)
		}
	}
}

// Fastify and the like load plugins/ in production: only a bundler's
// configuration beside it makes it part of the build.
func TestServerPluginsRunInProduction(t *testing.T) {
	m := build(t, map[string]string{
		"eslint.config.js": "module.exports = [];\n",
		"plugins/db.js":    "const fp = require('fastify-plugin');\nmodule.exports = fp(async function (f) { f.x = 1; });\n",
		"server.js":        "const fastify = require('fastify')();\nfastify.get('/x', async () => 1);\n",
	})
	if n := m.Node(m.Place("plugins/db.js", 2)); n == nil || n.Tier == archmap.TierDelivery {
		t.Errorf("a server's plugin is in %+v", n)
	}
}

func TestBuildNothing(t *testing.T) {
	if archmap.Build(nil) != nil {
		t.Error("no index, no map")
	}
}
