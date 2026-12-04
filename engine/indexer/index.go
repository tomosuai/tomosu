// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package indexer turns source code into code facts that checks run against.
//
// An index is a list of files, each with "sites": the units a check looks at,
// such as one call, one except handler, one loop or one function. Each site
// carries plain facts (strings, numbers, booleans, lists, maps) and no source
// text beyond short, truncated fragments such as an argument expression or a
// SQL string. Detection logic lives in the rules, not here: the indexer
// describes code neutrally and the rules decide what is risky.
//
// Language indexers (python first) implement Language and register with
// Register so new languages plug in without touching the scanner.
package indexer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/tomosuai/tomosu/engine/fixspec"
)

// SchemaVersion of the index format. Bump on incompatible changes.
const SchemaVersion = 1

// Site kinds shared across languages. A language may add its own.
const (
	SiteCall     = "call"     // a function or method call
	SiteExcept   = "except"   // an error handler (Python except clause)
	SiteLoop     = "loop"     // a for/while statement
	SiteFunction = "function" // a function or method definition
	SiteIfNone   = "if_none"  // a branch taken when a value is missing (if x is None / if not x)
	SiteSQL      = "sql"      // a string literal that reads as SQL
	SiteLog      = "log"      // a log statement with a literal message
)

// Site is one unit a check can match.
type Site struct {
	Kind    string         `json:"kind"`
	Line    int            `json:"line"`
	EndLine int            `json:"end_line"`
	Col     int            `json:"col"`
	Symbol  string         `json:"symbol,omitempty"` // enclosing function, e.g. "PaymentClient.charge"
	Facts   map[string]any `json:"facts"`
}

// File is one indexed source file.
type File struct {
	Path        string         `json:"path"` // slash-separated, relative to the repository root
	Language    string         `json:"language"`
	SHA256      string         `json:"sha256"`
	Lines       int            `json:"lines"`
	ParseErrors int            `json:"parse_errors,omitempty"`
	Facts       map[string]any `json:"facts"` // file-level facts, exposed to checks as `code`
	Sites       []Site         `json:"sites"`
	// FixMarkers are the checks whose applied fixes are marked in this file
	// (the "# tomosu: <check-id>" comment every fix adds), so each commit's
	// index says which fixes it contains (used by fix safety).
	FixMarkers []string `json:"fix_markers,omitempty"`
	// Bindings are the names this file's imports bind, for the link pass
	// to resolve names re-exported by the repository's own modules
	// (`from .compat import httpx`, where compat.py does `import httpx`).
	// Filled by the Python indexer; not part of the stored index.
	Bindings []ImportBinding `json:"-"`
}

// ImportBinding is one name an import statement binds.
type ImportBinding struct {
	Name string // the local name
	// Target is what the name refers to; a relative import keeps its
	// leading dots ("..util.client"), resolved against the file's package.
	Target string
	// Prefix is how callees resolved through the name start, as the
	// indexer wrote them.
	Prefix string
	// TopLevel: bound at module level, so other modules can import it.
	TopLevel bool
}

// Index is the code index for one repository at one commit.
type Index struct {
	SchemaVersion int    `json:"schema_version"`
	Repo          string `json:"repo,omitempty"`
	Commit        string `json:"commit,omitempty"`
	// Version is the release label this commit is deployed as, when it is
	// not the commit itself (matched against service.version).
	Version string `json:"version,omitempty"`
	// Services names the runtime services (service.name) built from this
	// repository, so production data is linked to the right code.
	Services []string `json:"services,omitempty"`
	Files    []File   `json:"files"`
	Skipped  []Skip   `json:"skipped,omitempty"`
	// Projects are the packages and modules found from dependency
	// manifests, with their libraries and runtime (see CodeFacts).
	Projects []Project `json:"projects,omitempty"`
}

// Skip records a file the indexer did not index and why.
type Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Language indexes one language. Implementations must be safe to use from
// one goroutine at a time; the scanner creates one per worker.
type Language interface {
	Name() string
	// Extensions handled, with the dot (".py").
	Extensions() []string
	// Index parses src. path is used only for facts such as is_test.
	Index(path string, src []byte) (File, error)
	// Close releases parser resources.
	Close()
}

var (
	langMu sync.RWMutex
	langs  = map[string]func() Language{}
)

// Register adds a language indexer factory.
func Register(name string, factory func() Language) {
	langMu.Lock()
	defer langMu.Unlock()
	langs[name] = factory
}

// New returns a fresh indexer for a language.
func New(name string) (Language, error) {
	langMu.RLock()
	defer langMu.RUnlock()
	f, ok := langs[name]
	if !ok {
		return nil, fmt.Errorf("no indexer for language %q", name)
	}
	return f(), nil
}

// ExtensionFor returns the first file extension of a registered language.
func ExtensionFor(name string) (string, bool) {
	l, err := New(name)
	if err != nil {
		return "", false
	}
	defer l.Close()
	if exts := l.Extensions(); len(exts) > 0 {
		return exts[0], true
	}
	return "", false
}

// ForExtension returns the language registered for a file extension.
func ForExtension(ext string) (string, bool) {
	langMu.RLock()
	defer langMu.RUnlock()
	names := make([]string, 0, len(langs))
	for n := range langs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		l := langs[n]()
		exts := l.Extensions()
		l.Close()
		for _, e := range exts {
			if strings.EqualFold(e, ext) {
				return n, true
			}
		}
	}
	return "", false
}

// IsTestPath reports whether a slash-separated path looks like test code.
//
// Python: test_*.py, *_test.py, conftest.py. JavaScript and TypeScript:
// *.test.*, *.spec.*, *_test.*, setupTests.*. Any language: anything under a
// tests/, test/, testing/, __tests__/, __mocks__/, e2e/, integration-tests/ or
// testutil/ directory.
func IsTestPath(p string) bool {
	base := path.Base(p)
	name := base
	if i := strings.LastIndex(base, "."); i > 0 {
		name = base[:i]
	}
	switch {
	case strings.HasPrefix(base, "test_"), base == "conftest.py":
		return true
	case strings.HasSuffix(name, "_test"), strings.HasSuffix(name, ".test"),
		strings.HasSuffix(name, ".spec"), strings.HasSuffix(name, "-test"), strings.HasSuffix(name, "-spec"):
		return true
	case name == "setupTests", name == "jest.setup", name == "jest.config", name == "vitest.config":
		return true
	}
	for _, part := range strings.Split(path.Dir(p), "/") {
		switch part {
		case "tests", "test", "testing", "__tests__", "__mocks__", "e2e", "e2e-tests", "e2e_tests",
			"integration-tests", "integration_tests", "testutil", "testutils", "testhelpers":
			return true
		}
	}
	return false
}

// Sum returns the hex SHA-256 of src.
func Sum(src []byte) string {
	s := sha256.Sum256(src)
	return hex.EncodeToString(s[:])
}

// Truncate shortens s to at most n bytes on a rune boundary, adding "…".
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// Fixer is implemented by languages that can apply fix templates. It returns
// insertions only; package fixes applies and verifies them.
type Fixer interface {
	FixEdits(f *File, src []byte, site *Site, spec *fixspec.Spec, marker string) ([]fixspec.Edit, error)
}
