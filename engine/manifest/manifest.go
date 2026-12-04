// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package manifest reads dependency manifests and lockfiles so checks can
// depend on library and runtime versions: requirements*.txt, pyproject.toml,
// poetry.lock, .python-version (Python); package.json, package-lock.json,
// .nvmrc (Node); go.mod (Go); Cargo.toml, Cargo.lock, rust-toolchain.toml
// (Rust). Locked versions win over declared requirements. Only names,
// versions and runtime requirements are kept: no other file content.
package manifest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/tomosuai/tomosu/engine/indexer"
)

// file kinds, in the order they are applied: declared first, then locked.
var kinds = []struct {
	eco, name string
	glob      bool
	parse     func(b []byte, p *indexer.Project) bool
}{
	{"python", "requirements*.txt", true, parseRequirements},
	{"python", "pyproject.toml", false, parsePyproject},
	{"python", ".python-version", false, parseVersionFile},
	{"python", "poetry.lock", false, parseTOMLLock},
	{"node", "package.json", false, parsePackageJSON},
	{"node", ".nvmrc", false, parseVersionFile},
	{"node", "package-lock.json", false, parsePackageLock},
	{"go", "go.mod", false, parseGoMod},
	{"rust", "Cargo.toml", false, parseCargo},
	{"rust", "rust-toolchain.toml", false, parseRustToolchain},
	{"rust", "Cargo.lock", false, parseTOMLLock},
}

// maxManifest caps the size of a manifest or lockfile read.
const maxManifest = 16 << 20

// Discover finds the projects that the given source files belong to: it
// looks for manifests in each file's directory and every directory above it
// up to root. Manifests inside vendored folders are ignored.
func Discover(root string, files []string) []indexer.Project {
	dirs := map[string]bool{}
	for _, f := range files {
		for d := indexer.Dir(f); ; d = indexer.Dir(d) {
			if dirs[d] {
				break
			}
			dirs[d] = true
			if d == "" {
				break
			}
		}
	}
	var out []indexer.Project
	for d := range dirs {
		if d != "" && indexer.Classify(d+"/x", nil) == indexer.ThirdPartyVendored {
			continue
		}
		byEco := map[string]*indexer.Project{}
		for _, k := range kinds {
			names := []string{k.name}
			if k.glob {
				names, _ = filepath.Glob(filepath.Join(root, filepath.FromSlash(d), k.name))
				sort.Strings(names)
				for i := range names {
					names[i] = filepath.Base(names[i])
				}
			}
			for _, name := range names {
				full := filepath.Join(root, filepath.FromSlash(d), name)
				st, err := os.Stat(full)
				if err != nil || st.IsDir() || st.Size() > maxManifest {
					continue
				}
				b, err := os.ReadFile(full)
				if err != nil {
					continue
				}
				p := byEco[k.eco]
				if p == nil {
					p = &indexer.Project{Path: d, Ecosystem: k.eco, Dependencies: map[string]string{}}
				}
				if k.parse(b, p) {
					p.Manifests = append(p.Manifests, path.Join(d, name))
					byEco[k.eco] = p
				}
			}
		}
		for _, p := range byEco {
			if len(p.Dependencies) == 0 {
				p.Dependencies = nil
			}
			out = append(out, *p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Ecosystem < out[j].Ecosystem
	})
	return out
}

// --- Python ---

var pep508 = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:\[[^\]]*\])?\s*(?:\(([^)]*)\)|([^;]*))`)

// PyName normalizes a Python distribution name (PEP 503).
func PyName(n string) string {
	return strings.ToLower(regexp.MustCompile(`[-_.]+`).ReplaceAllString(n, "-"))
}

func pinned(spec string) string {
	spec = strings.TrimSpace(spec)
	if strings.HasPrefix(spec, "==") && !strings.ContainsAny(spec[2:], ",<>!~*") {
		return strings.TrimSpace(spec[2:])
	}
	return spec
}

func addRequirement(line string, p *indexer.Project) bool {
	m := pep508.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return false
	}
	spec := m[2]
	if spec == "" {
		spec = m[3]
	}
	name := PyName(m[1])
	if _, ok := p.Dependencies[name]; !ok {
		p.Dependencies[name] = pinned(spec)
	}
	return true
}

func parseRequirements(b []byte, p *indexer.Project) bool {
	found := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		l := sc.Text()
		if i := strings.Index(l, " #"); i >= 0 {
			l = l[:i]
		}
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "-") || strings.Contains(l, "://") ||
			strings.HasPrefix(l, ".") || strings.HasPrefix(l, "/") {
			continue
		}
		if addRequirement(l, p) {
			found = true
		}
	}
	return found
}

func parsePyproject(b []byte, p *indexer.Project) bool {
	var doc struct {
		Project struct {
			Dependencies   []string `toml:"dependencies"`
			RequiresPython string   `toml:"requires-python"`
		} `toml:"project"`
		Tool struct {
			Poetry struct {
				Dependencies map[string]any `toml:"dependencies"`
			} `toml:"poetry"`
		} `toml:"tool"`
	}
	if _, err := toml.Decode(string(b), &doc); err != nil {
		return false
	}
	found := false
	for _, d := range doc.Project.Dependencies {
		found = addRequirement(d, p) || found
	}
	if doc.Project.RequiresPython != "" {
		p.Runtime, found = doc.Project.RequiresPython, true
	}
	for name, v := range doc.Tool.Poetry.Dependencies {
		spec := tableVersion(v)
		if name == "python" {
			if p.Runtime == "" {
				p.Runtime = spec
			}
		} else if _, ok := p.Dependencies[PyName(name)]; !ok {
			p.Dependencies[PyName(name)] = spec
		}
		found = true
	}
	return found
}

// tableVersion reads `"1.2"` or `{ version = "1.2", ... }`; a dependency by
// path or git has no version and gives "path" or "git".
func tableVersion(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		if s, ok := t["version"].(string); ok {
			return s
		}
		for _, k := range []string{"path", "git", "workspace"} {
			if _, ok := t[k]; ok {
				return k
			}
		}
	}
	return ""
}

// parseTOMLLock reads poetry.lock and Cargo.lock: [[package]] name, version.
func parseTOMLLock(b []byte, p *indexer.Project) bool {
	var doc struct {
		Package []struct {
			Name    string `toml:"name"`
			Version string `toml:"version"`
		} `toml:"package"`
	}
	if _, err := toml.Decode(string(b), &doc); err != nil || len(doc.Package) == 0 {
		return false
	}
	for _, pk := range doc.Package {
		name := pk.Name
		if p.Ecosystem == "python" {
			name = PyName(name)
		}
		if _, declared := p.Dependencies[name]; declared {
			p.Dependencies[name] = pk.Version
		}
	}
	return true
}

func parseVersionFile(b []byte, p *indexer.Project) bool {
	v := strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "lts/")
	if _, _, ok := indexer.MinVersion(v); !ok || p.Runtime != "" {
		return false
	}
	p.Runtime = v
	return true
}

// --- Node ---

func parsePackageJSON(b []byte, p *indexer.Project) bool {
	var doc struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
		Engines              map[string]string `json:"engines"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return false
	}
	for _, m := range []map[string]string{doc.Dependencies, doc.OptionalDependencies, doc.PeerDependencies, doc.DevDependencies} {
		for k, v := range m {
			if _, ok := p.Dependencies[k]; !ok {
				p.Dependencies[k] = v
			}
		}
	}
	if n := doc.Engines["node"]; n != "" {
		p.Runtime = n
	}
	return true
}

func parsePackageLock(b []byte, p *indexer.Project) bool {
	var doc struct {
		Packages map[string]struct {
			Version string `json:"version"`
		} `json:"packages"`
		Dependencies map[string]struct {
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return false
	}
	for k, v := range doc.Packages {
		name, ok := strings.CutPrefix(k, "node_modules/")
		if !ok || strings.Contains(name, "/node_modules/") || v.Version == "" {
			continue
		}
		if _, declared := p.Dependencies[name]; declared {
			p.Dependencies[name] = v.Version
		}
	}
	for name, v := range doc.Dependencies {
		if _, declared := p.Dependencies[name]; declared && v.Version != "" {
			p.Dependencies[name] = v.Version
		}
	}
	return len(doc.Packages)+len(doc.Dependencies) > 0
}

// --- Go ---

func parseGoMod(b []byte, p *indexer.Project) bool {
	inReq := false
	for _, l := range strings.Split(string(b), "\n") {
		if i := strings.Index(l, "//"); i >= 0 {
			l = l[:i]
		}
		f := strings.Fields(l)
		switch {
		case len(f) == 0:
		case inReq && f[0] == ")":
			inReq = false
		case inReq && len(f) >= 2:
			p.Dependencies[f[0]] = f[1]
		case f[0] == "go" && len(f) == 2:
			p.Runtime = f[1]
		case f[0] == "module" && len(f) == 2:
			p.Module = strings.Trim(f[1], `"`)
		case f[0] == "require" && len(f) == 2 && f[1] == "(":
			inReq = true
		case f[0] == "require" && len(f) >= 3:
			p.Dependencies[f[1]] = f[2]
		}
	}
	return true
}

// --- Rust ---

func parseCargo(b []byte, p *indexer.Project) bool {
	var doc struct {
		Package struct {
			RustVersion string `toml:"rust-version"`
		} `toml:"package"`
		Dependencies map[string]any `toml:"dependencies"`
		Workspace    struct {
			Dependencies map[string]any `toml:"dependencies"`
		} `toml:"workspace"`
	}
	if _, err := toml.Decode(string(b), &doc); err != nil {
		return false
	}
	for _, m := range []map[string]any{doc.Dependencies, doc.Workspace.Dependencies} {
		for k, v := range m {
			if _, ok := p.Dependencies[k]; !ok {
				p.Dependencies[k] = tableVersion(v)
			}
		}
	}
	if doc.Package.RustVersion != "" {
		p.Runtime = doc.Package.RustVersion
	}
	return true
}

func parseRustToolchain(b []byte, p *indexer.Project) bool {
	var doc struct {
		Toolchain struct {
			Channel string `toml:"channel"`
		} `toml:"toolchain"`
	}
	if _, err := toml.Decode(string(b), &doc); err != nil || p.Runtime != "" {
		return false
	}
	if _, _, ok := indexer.MinVersion(doc.Toolchain.Channel); !ok {
		return false
	}
	p.Runtime = doc.Toolchain.Channel
	return true
}
