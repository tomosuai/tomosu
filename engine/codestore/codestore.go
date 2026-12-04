// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package codestore holds the code indexes the running engine links
// production data to. Indexes are built in CI or
// locally (`index`) and delivered to a folder, so the engine never needs
// repository credentials. Storage sits behind this package so object stores
// (S3, GCS) can be added later; v1 reads a local folder.
package codestore

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexpack"
	"github.com/tomosuai/tomosu/engine/link"
)

// Entry is one loaded index.
type Entry struct {
	Path     string
	Repo     string
	Commit   string
	Version  string
	Services []string
	Files    int
	Loaded   time.Time
	ModTime  time.Time
	View     *link.View
	// Index is the loaded index, for running pre-merge checks on it.
	Index *indexer.Index
}

// Resolution says which index applies to a running service version.
type Resolution struct {
	Entry *Entry
	// Match is "commit", "version" or "latest".
	Match string
	// Factor scales link confidence: 1 for an exact match, lower when the
	// running version could not be matched to an indexed commit.
	Factor float64
	Reason string
	// ThirdParty names the software a service was recognised as, such as
	// "LiteLLM Proxy", when it has no index: someone else's code, whose
	// traces are linked through the services that call it, so no index is
	// expected. Empty otherwise.
	ThirdParty string
}

// thirdPartyScopes maps the instrumentation scope of spans that only
// third-party software produces to that software's name.
var thirdPartyScopes = map[string]string{
	"litellm": "LiteLLM Proxy",
}

// ThirdPartyScope returns the software that spans from this instrumentation
// scope come from, or "" when the scope is not one of them.
func ThirdPartyScope(scope string) string {
	return thirdPartyScopes[scope]
}

// Store loads indexes from a folder.
type Store struct {
	dir     string
	maps    map[string]string // service -> repo
	mu      sync.RWMutex
	entries map[string]*Entry // by path
	errs    map[string]string
	verify  indexpack.Options
	// thirdParty holds services recognised from their spans as
	// third-party software (service -> software name).
	thirdParty map[string]string
}

// SetVerify sets how packaged indexes are verified: a keyring for their
// signatures, and whether unsigned indexes are refused.
func (s *Store) SetVerify(o indexpack.Options) {
	s.mu.Lock()
	s.verify = o
	s.mu.Unlock()
}

// Open returns a Store for dir. maps assigns services to repositories
// explicitly (service name -> repo name or URL).
func Open(dir string, maps map[string]string) *Store {
	return &Store{dir: dir, maps: maps, entries: map[string]*Entry{}, errs: map[string]string{}, thirdParty: map[string]string{}}
}

// MarkThirdParty records that a service's spans come from third-party
// software (see ThirdPartyScope). It only changes what Resolve says when the
// service has no index: an index built for it is always used.
func (s *Store) MarkThirdParty(service, software string) {
	if service == "" || software == "" {
		return
	}
	s.mu.Lock()
	if s.thirdParty == nil {
		s.thirdParty = map[string]string{}
	}
	s.thirdParty[service] = software
	s.mu.Unlock()
}

// ThirdParty reports the software a service was recognised as, or "".
func (s *Store) ThirdParty(service string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.thirdParty[service]
}

// Reload loads new or changed index files and forgets deleted ones.
func (s *Store) Reload() error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	seen := map[string]bool{}
	err := filepath.WalkDir(s.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !indexpack.IsIndexFile(p) {
			return err
		}
		// A compressed index is loaded through its manifest when it has one.
		if strings.HasSuffix(p, indexpack.DataExt) {
			if _, serr := os.Stat(strings.TrimSuffix(p, indexpack.DataExt) + indexpack.ManifestExt); serr == nil {
				return nil
			}
		}
		seen[p] = true
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		s.mu.RLock()
		cur := s.entries[p]
		s.mu.RUnlock()
		if cur != nil && cur.ModTime.Equal(fi.ModTime()) {
			return nil
		}
		s.mu.RLock()
		verify := s.verify
		s.mu.RUnlock()
		e, lerr := load(p, fi.ModTime(), verify)
		s.mu.Lock()
		if lerr != nil {
			s.errs[p] = lerr.Error()
		} else {
			delete(s.errs, p)
			s.entries[p] = e
		}
		s.mu.Unlock()
		return nil
	})
	s.mu.Lock()
	for p := range s.entries {
		if !seen[p] {
			delete(s.entries, p)
		}
	}
	s.mu.Unlock()
	return err
}

func load(p string, mod time.Time, verify indexpack.Options) (*Entry, error) {
	ip, _, err := indexpack.Load(p, verify)
	if err != nil {
		return nil, err
	}
	idx := *ip
	return &Entry{Path: p, Repo: idx.Repo, Commit: idx.Commit, Version: idx.Version, Services: idx.Services,
		Files: len(idx.Files), Loaded: time.Now(), ModTime: mod, View: link.NewView(&idx), Index: &idx}, nil
}

// Watch reloads every interval until stop is closed.
func (s *Store) Watch(stop <-chan struct{}, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			_ = s.Reload()
		}
	}
}

func norm(s string) string {
	s = strings.ToLower(strings.TrimSuffix(s, ".git"))
	s = s[strings.LastIndexAny(s, "/:")+1:]
	return strings.NewReplacer("-", "", "_", "", ".", "").Replace(s)
}

// candidates returns the indexes of the repository a service is built from.
func (s *Store) candidates(service string) []*Entry {
	var out []*Entry
	want := s.maps[service]
	for _, e := range s.entries {
		switch {
		case want != "":
			if e.Repo == want || norm(e.Repo) == norm(want) {
				out = append(out, e)
			}
		default:
			named := false
			for _, sv := range e.Services {
				if sv == service {
					named = true
				}
			}
			if named || (len(e.Services) == 0 && e.Repo != "" && norm(e.Repo) == norm(service)) {
				out = append(out, e)
			}
		}
	}
	return out
}

var hexRe = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

// Resolve picks the index for a service at a running version. It never
// guesses across repositories: with no index for the service, Entry is nil.
func (s *Store) Resolve(service, version string) Resolution {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cs := s.candidates(service)
	if len(cs) == 0 {
		if sw := s.thirdParty[service]; sw != "" {
			return Resolution{ThirdParty: sw, Reason: sw + " (third-party software): no code index needed; its traces are linked to code through the services that call it. If this is your own service, build an index with `index --service " + service + "`"}
		}
		return Resolution{Reason: "no code index for service " + service + " (build one with `index --service " + service + "` and put it in the index folder)"}
	}
	if version != "" {
		v := strings.ToLower(strings.TrimPrefix(version, "v"))
		for _, e := range cs {
			if hexRe.MatchString(version) && e.Commit != "" && strings.HasPrefix(strings.ToLower(e.Commit), strings.ToLower(version)) {
				return Resolution{Entry: e, Match: "commit", Factor: 1, Reason: "service.version matches indexed commit"}
			}
			if e.Version != "" && strings.ToLower(strings.TrimPrefix(e.Version, "v")) == v {
				return Resolution{Entry: e, Match: "version", Factor: 1, Reason: "service.version matches the index's version label"}
			}
		}
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].ModTime.After(cs[j].ModTime) })
	reason := "service.version is missing, so the newest index is used"
	if version != "" {
		reason = fmt.Sprintf("service.version %q matches no indexed commit or label, so the newest index is used", version)
	}
	return Resolution{Entry: cs[0], Match: "latest", Factor: 0.7, Reason: reason}
}

// Latest returns, per repository, the most recently delivered index: the
// code the engine treats as current for pre-merge checks.
func (s *Store) Latest() []*Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	best := map[string]*Entry{}
	for _, e := range s.entries {
		k := norm(e.Repo)
		if k == "" {
			k = e.Path
		}
		if b := best[k]; b == nil || e.ModTime.After(b.ModTime) {
			best[k] = e
		}
	}
	out := make([]*Entry, 0, len(best))
	for _, e := range best {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// All returns every loaded index, newest first.
func (s *Store) All() []*Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Entry, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime.After(out[j].ModTime) })
	return out
}

// Summary describes the loaded indexes and load errors.
type Summary struct {
	Indexes []IndexInfo       `json:"indexes"`
	Errors  map[string]string `json:"errors,omitempty"`
	Dir     string            `json:"dir"`
}

// IndexInfo describes one index.
type IndexInfo struct {
	File     string    `json:"file"`
	Path     string    `json:"path,omitempty"` // where the file is on disk
	Bytes    int64     `json:"bytes,omitempty"`
	Repo     string    `json:"repo"`
	Commit   string    `json:"commit"`
	Version  string    `json:"version,omitempty"`
	Services []string  `json:"services,omitempty"`
	Files    int       `json:"files"`
	Loaded   time.Time `json:"loaded"`
	// Languages, Lines and Sites say what is actually in the index, so a
	// reader can see what the checks run against rather than taking the
	// engine's word that something was indexed.
	Languages []string       `json:"languages,omitempty"`
	Lines     int            `json:"lines,omitempty"`
	Sites     int            `json:"sites,omitempty"`
	ByKind    map[string]int `json:"by_kind,omitempty"`
	// Contents is one row per indexed file.
	Contents []FileInfo `json:"contents,omitempty"`
}

// FileInfo is one file inside an index.
type FileInfo struct {
	Path     string         `json:"path"`
	Language string         `json:"language"`
	Lines    int            `json:"lines"`
	Sites    int            `json:"sites"`
	ByKind   map[string]int `json:"by_kind,omitempty"`
	// ParseErrors is how much of the file the parser could not read.
	ParseErrors int `json:"parse_errors,omitempty"`
}

// describe reads what an index holds: its languages, how many lines it
// covers, and the sites by kind. The checks run against these, so the
// console can show them instead of only a file count.
func describe(ix *indexer.Index) (langs []string, lines, sites int, byKind map[string]int, contents []FileInfo) {
	byKind = map[string]int{}
	seen := map[string]bool{}
	if ix == nil {
		return nil, 0, 0, byKind, nil
	}
	for _, f := range ix.Files {
		if f.Language != "" && !seen[f.Language] {
			seen[f.Language] = true
			langs = append(langs, f.Language)
		}
		fi := FileInfo{Path: f.Path, Language: f.Language, Lines: f.Lines, Sites: len(f.Sites),
			ParseErrors: f.ParseErrors, ByKind: map[string]int{}}
		for _, st := range f.Sites {
			byKind[st.Kind]++
			fi.ByKind[st.Kind]++
		}
		lines += f.Lines
		sites += len(f.Sites)
		contents = append(contents, fi)
	}
	sort.Strings(langs)
	sort.Slice(contents, func(i, j int) bool {
		if contents[i].Sites != contents[j].Sites {
			return contents[i].Sites > contents[j].Sites
		}
		return contents[i].Path < contents[j].Path
	})
	return langs, lines, sites, byKind, contents
}

// Describe is describe for callers outside this package: what an index
// holds, file by file (the branch scans keep it after their code is gone).
func Describe(ix *indexer.Index) (langs []string, lines, sites int, byKind map[string]int, contents []FileInfo) {
	return describe(ix)
}

// Summary lists loaded indexes.
func (s *Store) Summary() Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := Summary{Dir: s.dir, Errors: map[string]string{}}
	for _, e := range s.entries {
		langs, lines, sites, byKind, contents := describe(e.Index)
		var size int64
		if fi, err := os.Stat(e.Path); err == nil {
			size = fi.Size()
		}
		out.Indexes = append(out.Indexes, IndexInfo{File: filepath.Base(e.Path), Path: e.Path, Bytes: size,
			Repo: e.Repo, Commit: e.Commit, Version: e.Version, Services: e.Services, Files: e.Files, Loaded: e.Loaded,
			Languages: langs, Lines: lines, Sites: sites, ByKind: byKind, Contents: contents})
	}
	sort.Slice(out.Indexes, func(i, j int) bool { return out.Indexes[i].File < out.Indexes[j].File })
	for k, v := range s.errs {
		out.Errors[filepath.Base(k)] = v
	}
	return out
}

// Deployed returns the index of a repository at a commit (the newest index
// of the repository when commit is empty or not indexed) and the index
// delivered before it with a different commit, so a runtime investigation
// can see what changed since the previous deploy. Either
// may be nil.
func (s *Store) Deployed(repo, commit string) (cur, prev *Entry) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var es []*Entry
	for _, e := range s.entries {
		if e.Repo != "" && norm(e.Repo) == norm(repo) {
			es = append(es, e)
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i].ModTime.After(es[j].ModTime) })
	at := -1
	for i, e := range es {
		if commit != "" && e.Commit != "" && (strings.HasPrefix(e.Commit, commit) || strings.HasPrefix(commit, e.Commit)) {
			at = i
			break
		}
	}
	if at < 0 && len(es) > 0 {
		at = 0
	}
	if at < 0 {
		return nil, nil
	}
	cur = es[at]
	for _, e := range es[at+1:] {
		if e.Commit != cur.Commit {
			return cur, e
		}
	}
	return cur, nil
}
