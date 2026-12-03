// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package manifest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
)

func write(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func find(ps []indexer.Project, path, eco string) *indexer.Project {
	for i := range ps {
		if ps[i].Path == path && ps[i].Ecosystem == eco {
			return &ps[i]
		}
	}
	return nil
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	// Python: requirements + pyproject + poetry lock
	write(t, root, "svc/requirements.txt", "# deps\nrequests==2.31.0\nhttpx>=0.27,<1 ; python_version >= '3.8'\n-e ./local\nDjango[bcrypt]~=4.2  # web\n")
	write(t, root, "svc/pyproject.toml", "[project]\nrequires-python = \">=3.11\"\ndependencies = [\"redis>=5\"]\n")
	write(t, root, "svc/app.py", "x = 1\n")
	write(t, root, "poetrysvc/pyproject.toml", "[tool.poetry.dependencies]\npython = \"^3.10\"\nCelery = { version = \"^5.3\", extras = [\"redis\"] }\n")
	write(t, root, "poetrysvc/poetry.lock", "[[package]]\nname = \"celery\"\nversion = \"5.3.6\"\n\n[[package]]\nname = \"kombu\"\nversion = \"5.3.4\"\n")
	write(t, root, "poetrysvc/tasks.py", "x = 1\n")
	// Node: package.json + lock + .nvmrc ignored when engines set
	write(t, root, "web/package.json", `{"dependencies":{"axios":"^1.6.0"},"devDependencies":{"typescript":"~5.4"},"engines":{"node":">=18.17"}}`)
	write(t, root, "web/package-lock.json", `{"lockfileVersion":3,"packages":{"":{},"node_modules/axios":{"version":"1.6.8"},"node_modules/axios/node_modules/follow-redirects":{"version":"1.15.6"},"node_modules/left-pad":{"version":"1.3.0"}}}`)
	write(t, root, "web/src/index.ts", "export {}\n")
	// Go
	write(t, root, "api/go.mod", "module example.com/api\n\ngo 1.22.1\n\nrequire (\n\tgithub.com/go-chi/chi/v5 v5.0.12 // indirect\n\tgolang.org/x/sync v0.7.0\n)\nrequire github.com/redis/go-redis/v9 v9.5.1\n")
	write(t, root, "api/cmd/main.go", "package main\n")
	// Rust
	write(t, root, "worker/Cargo.toml", "[package]\nname = \"w\"\nrust-version = \"1.76\"\n\n[dependencies]\nreqwest = { version = \"0.12\", features = [\"json\"] }\ntokio = \"1\"\nlocal = { path = \"../local\" }\n")
	write(t, root, "worker/Cargo.lock", "[[package]]\nname = \"reqwest\"\nversion = \"0.12.4\"\n\n[[package]]\nname = \"hyper\"\nversion = \"1.3.1\"\n")
	write(t, root, "worker/src/main.rs", "fn main() {}\n")
	// Vendored manifests are ignored.
	write(t, root, "api/vendor/x/go.mod", "module x\n\ngo 1.10\n")
	write(t, root, "api/vendor/x/x.go", "package x\n")

	ps := Discover(root, []string{"svc/app.py", "poetrysvc/tasks.py", "web/src/index.ts", "api/cmd/main.go", "worker/src/main.rs", "api/vendor/x/x.go"})

	py := find(ps, "svc", "python")
	if py == nil || py.Runtime != ">=3.11" || py.Dependencies["requests"] != "2.31.0" || py.Dependencies["httpx"] != ">=0.27,<1" ||
		py.Dependencies["django"] != "~=4.2" || py.Dependencies["redis"] != ">=5" || len(py.Dependencies) != 4 {
		t.Errorf("python project: %+v", py)
	}
	po := find(ps, "poetrysvc", "python")
	if po == nil || po.Runtime != "^3.10" || po.Dependencies["celery"] != "5.3.6" || po.Dependencies["kombu"] != "" {
		t.Errorf("poetry project: %+v", po)
	}
	node := find(ps, "web", "node")
	if node == nil || node.Runtime != ">=18.17" || node.Dependencies["axios"] != "1.6.8" || node.Dependencies["typescript"] != "~5.4" || node.Dependencies["left-pad"] != "" {
		t.Errorf("node project: %+v", node)
	}
	gp := find(ps, "api", "go")
	if gp == nil || gp.Runtime != "1.22.1" || gp.Dependencies["golang.org/x/sync"] != "v0.7.0" || gp.Dependencies["github.com/redis/go-redis/v9"] != "v9.5.1" ||
		gp.Dependencies["github.com/go-chi/chi/v5"] != "v5.0.12" {
		t.Errorf("go project: %+v", gp)
	}
	rs := find(ps, "worker", "rust")
	if rs == nil || rs.Runtime != "1.76" || rs.Dependencies["reqwest"] != "0.12.4" || rs.Dependencies["tokio"] != "1" || rs.Dependencies["local"] != "path" || rs.Dependencies["hyper"] != "" {
		t.Errorf("rust project: %+v", rs)
	}
	if find(ps, "api/vendor/x", "go") != nil {
		t.Error("a vendored manifest was read")
	}
}

func TestBrokenManifestsAreIgnored(t *testing.T) {
	root := t.TempDir()
	write(t, root, "package.json", "{not json")
	write(t, root, "Cargo.toml", "[package\n")
	write(t, root, "a.ts", "export {}\n")
	write(t, root, "b.rs", "fn main() {}\n")
	if ps := Discover(root, []string{"a.ts", "b.rs"}); len(ps) != 0 {
		t.Errorf("broken manifests produced projects: %+v", ps)
	}
}
