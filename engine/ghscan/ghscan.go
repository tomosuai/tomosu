// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package ghscan scans a branch of a GitHub repository on demand, through
// the customer's own GitHub App: it lists branches, downloads one branch's
// code into a temporary folder on the engine's machine, runs the pre-merge
// checks on it and deletes the folder. Only the findings are kept (file
// names, lines and, for each fix, the few lines it changes), in the
// engine's data folder; the code itself is not.
package ghscan

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/codestore"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
	"github.com/tomosuai/tomosu/engine/state"
)

// Limits on what one scan downloads.
var (
	MaxDownload = int64(300 << 20) // compressed
	MaxExtract  = int64(1 << 30)   // uncompressed
	MaxFiles    = 100000
)

// Branch is one branch of a repository.
type Branch struct {
	Name      string `json:"name"`
	SHA       string `json:"sha"`
	Protected bool   `json:"protected"`
}

// Branches lists a repository's branches (up to 1,000), default first.
func Branches(ctx context.Context, hosts ghapp.Hosts, token, repo string) ([]Branch, string, error) {
	cl := ghapp.NewClient(hosts)
	var info struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := cl.API(ctx, "GET", "/repos/"+repo, token, nil, &info); err != nil {
		return nil, "", err
	}
	var out []Branch
	for page := 1; page <= 10; page++ {
		var bs []struct {
			Name   string `json:"name"`
			Commit struct {
				SHA string `json:"sha"`
			} `json:"commit"`
			Protected bool `json:"protected"`
		}
		if err := cl.API(ctx, "GET", fmt.Sprintf("/repos/%s/branches?per_page=100&page=%d", repo, page), token, nil, &bs); err != nil {
			return nil, "", err
		}
		for _, b := range bs {
			out = append(out, Branch{Name: b.Name, SHA: b.Commit.SHA, Protected: b.Protected})
		}
		if len(bs) < 100 {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Name == info.DefaultBranch) != (out[j].Name == info.DefaultBranch) {
			return out[i].Name == info.DefaultBranch
		}
		return out[i].Name < out[j].Name
	})
	return out, info.DefaultBranch, nil
}

// Head returns the commit a branch points at (found in the branch list, so
// names with slashes need no escaping).
func Head(ctx context.Context, hosts ghapp.Hosts, token, repo, branch string) (string, error) {
	bs, _, err := Branches(ctx, hosts, token, repo)
	if err != nil {
		if ghapp.IsStatus(err, 404) {
			return "", fmt.Errorf("%s is not reachable with your GitHub sign-in: is the app installed on it?", repo)
		}
		return "", err
	}
	for _, b := range bs {
		if b.Name == branch {
			return b.SHA, nil
		}
	}
	return "", fmt.Errorf("%s has no branch %q", repo, branch)
}

// Download fetches ref's code as an archive and unpacks it into dir. It
// skips links and anything that would land outside dir, and stops at the
// size limits.
func Download(ctx context.Context, hosts ghapp.Hosts, token, repo, ref, dir string) error {
	return DownloadWithProgress(ctx, hosts, token, repo, ref, dir, nil)
}

// countingReader reports how far a download has got, from 0 to 1. When
// GitHub does not say how big the archive is, it estimates.
type countingReader struct {
	r      io.Reader
	n      int64
	size   int64
	last   time.Time
	report func(float64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if time.Since(c.last) > 200*time.Millisecond {
		c.last = time.Now()
		f := 1 - math.Exp(-float64(c.n)/float64(8<<20)) // unknown size: approach 1
		if c.size > 0 {
			f = float64(c.n) / float64(c.size)
		}
		c.report(math.Min(f, 0.99))
	}
	return n, err
}

// DownloadWithProgress is Download, reporting progress (0 to 1) as it goes.
func DownloadWithProgress(ctx context.Context, hosts ghapp.Hosts, token, repo, ref, dir string, progress func(float64)) error {
	req, err := http.NewRequestWithContext(ctx, "GET", hosts.API+"/repos/"+repo+"/tarball/"+ref, nil)
	if err != nil {
		return err
	}
	if token != "" { // public repositories need no sign-in
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := safehttp.Guard(&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return &ghapp.Error{Status: res.StatusCode, Body: string(b)}
	}
	return Extract(res.Body, res.ContentLength, repo, ref, dir, progress)
}

// Source is somewhere else to read a repository from (GitLab, Bitbucket),
// bound to the person's sign-in. Branch scans use it instead of GitHub
// when set.
type Source interface {
	Head(ctx context.Context, repo, branch string) (string, error)
	Download(ctx context.Context, repo, ref, dir string, progress func(float64)) error
}

// Extract unpacks a gzipped tar archive whose entries sit under one top
// folder (as GitHub, GitLab and Bitbucket all serve them) into dir. It
// skips links and anything that would land outside dir, and stops at the
// size limits. size may be -1 when unknown.
func Extract(r io.Reader, size int64, repo, ref, dir string, progress func(float64)) error {
	var body io.Reader = io.LimitReader(r, MaxDownload)
	if progress != nil {
		body = &countingReader{r: body, size: size, report: progress}
	}
	gz, err := gzip.NewReader(body)
	if err != nil {
		return fmt.Errorf("reading the archive: %w", err)
	}
	tr := tar.NewReader(gz)
	var total int64
	files := 0
	root, _ := filepath.Abs(dir)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading the archive: %w", err)
		}
		// GitHub puts everything under one top folder (owner-repo-sha/).
		name := h.Name
		if i := strings.IndexByte(name, '/'); i >= 0 {
			name = name[i+1:]
		} else {
			continue
		}
		if name == "" || h.Typeflag != tar.TypeReg {
			continue
		}
		dst := filepath.Join(root, filepath.FromSlash(name))
		if !strings.HasPrefix(dst, root+string(os.PathSeparator)) {
			continue
		}
		files++
		total += h.Size
		if files > MaxFiles || total > MaxExtract {
			return fmt.Errorf("%s at %s is too large to scan here (over %d files or %d MB)", repo, ref, MaxFiles, MaxExtract>>20)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, io.LimitReader(tr, h.Size))
		f.Close()
		if err != nil {
			return err
		}
	}
}

// Scan is one branch scan's result: findings, not the code.
type Scan struct {
	// ID names this scan. Scanning a branch again makes a new scan with its
	// own id; rows stored before ids existed get one when read.
	ID     string    `json:"id,omitempty"`
	Repo   string    `json:"repo"`
	Branch string    `json:"branch"`
	Commit string    `json:"commit,omitempty"`
	At     time.Time `json:"at"`
	By     string    `json:"by,omitempty"`
	Files  int       `json:"files"`
	// Visibility is "public" or "private" on GitHub ("" for older scans).
	Visibility string `json:"visibility,omitempty"`
	// Host is "gitlab" or "bitbucket" for a repository read from there;
	// empty for GitHub.
	Host     string            `json:"host,omitempty"`
	Findings []finding.Finding `json:"findings"`
	Rules    string            `json:"rules"`
	// Model is what model assist did on this scan, or "" when the scan was
	// rules only. The page shows it, so a scan that quietly ran without the
	// model cannot be mistaken for one that ran with it.
	Model string `json:"model,omitempty"`
	// Indexed is what the scan's index held, file by file - languages,
	// lines and the kinds of code the checks run against, never the code -
	// kept because the code itself is deleted when the scan ends.
	Indexed   []codestore.FileInfo `json:"indexed,omitempty"`
	Languages []string             `json:"languages,omitempty"`
	Lines     int                  `json:"lines,omitempty"`
	// Architecture is how the code fits together, worked out while the scan
	// had it: names, paths and line ranges, never code. Nil for scans made
	// before it was recorded.
	Architecture *archmap.Map `json:"architecture,omitempty"`
	// Applied are the ids of the checks that had something to check in this
	// scan's code (see premerge.Applicability), kept because the code is
	// deleted when the scan ends. AppliedKnown is false for scans made before
	// it was recorded, where every check is taken to apply.
	Applied      []string `json:"applied_checks,omitempty"`
	AppliedKnown bool     `json:"applied_known,omitempty"`
}

// ID makes a branch finding's id distinct from the same finding on another
// branch, so decisions on one branch do not hide it on another.
func ID(id, branch string) string {
	h := sha256.Sum256([]byte(id + "@" + branch))
	return "fb-" + hex.EncodeToString(h[:6])
}

// Request is what to scan, and with what.
type Request struct {
	Hosts        ghapp.Hosts
	Token        string
	Repo, Branch string
	By           string
	Checks       []*rules.Check
	RulesVersion string
	Eval         *rules.Evaluator
	// Assist, when set, is given the findings before the downloaded code is
	// deleted, with the index and the folder it was built from. It is how
	// model assist reaches a branch scan without this package knowing about
	// models. Nil (the default) scans with the rules alone.
	// It returns the findings to keep and one line describing what it did,
	// and may add claims about them to arch (nil when there is no map).
	Assist func(ctx context.Context, idx *indexer.Index, root string, arch *archmap.Map, fs []finding.Finding) ([]finding.Finding, string)
	// Visibility is recorded on the scan ("public" or "private").
	Visibility string
	// Progress, when set, is told what the scan is doing and how far it is
	// (0 to 100).
	Progress func(stage string, pct int)
	// Source and Host, when set, read the repository from GitLab or
	// Bitbucket instead of GitHub; Host is recorded on the scan and its
	// findings.
	Source Source
	Host   string
}

// Info is what GitHub says about a repository.
type Info struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
}

// RepoInfo looks a repository up (token may be empty for public ones).
func RepoInfo(ctx context.Context, hosts ghapp.Hosts, token, repo string) (Info, error) {
	var in Info
	err := ghapp.NewClient(hosts).API(ctx, "GET", "/repos/"+repo, token, nil, &in)
	return in, err
}

// ParseRepo accepts owner/name, a github.com address or a clone address
// and returns owner/name.
func ParseRepo(s string) (string, error) {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://", "http://", "git@", "www."} {
		s = strings.TrimPrefix(s, p)
	}
	if i := strings.Index(s, "github.com"); i >= 0 {
		s = strings.TrimLeft(s[i+len("github.com"):], ":/")
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	parts := strings.Split(s, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", errors.New("give the repository as owner/name, or paste its GitHub address")
	}
	name := strings.TrimSuffix(parts[1], ".git")
	for _, x := range []string{parts[0], name} {
		for _, c := range x {
			if !(c == '-' || c == '_' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				return "", fmt.Errorf("%q is not a GitHub repository name", parts[0]+"/"+name)
			}
		}
	}
	return parts[0] + "/" + name, nil
}

// Run downloads the branch, runs the checks and deletes the code.
func Run(ctx context.Context, r Request) (*Scan, error) {
	if r.Repo == "" || r.Branch == "" {
		return nil, errors.New("choose a repository and a branch")
	}
	step := func(stage string, pct int) {
		if r.Progress != nil {
			r.Progress(stage, pct)
		}
	}
	// With the model asked, its work takes the second half of the bar.
	scale := func(pct int) int {
		if r.Assist != nil {
			return pct * 55 / 100
		}
		return pct
	}
	step("Finding the branch", 2)
	head := func() (string, error) { return Head(ctx, r.Hosts, r.Token, r.Repo, r.Branch) }
	download := func(dir, sha string, progress func(float64)) error {
		return DownloadWithProgress(ctx, r.Hosts, r.Token, r.Repo, sha, dir, progress)
	}
	if r.Source != nil {
		head = func() (string, error) { return r.Source.Head(ctx, r.Repo, r.Branch) }
		download = func(dir, sha string, progress func(float64)) error {
			return r.Source.Download(ctx, r.Repo, sha, dir, progress)
		}
	}
	sha, err := head()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "branch-scan-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	step("Downloading the code", scale(5))
	if err := download(dir, sha, func(f float64) { step("Downloading the code", scale(5+int(f*45))) }); err != nil {
		return nil, err
	}
	step("Reading the code", scale(52))
	idx, err := premerge.IndexRepo(ctx, dir, premerge.IndexOptions{Repo: r.Repo, Commit: sha})
	if err != nil {
		return nil, err
	}
	step("Running the checks", scale(75))
	res, err := premerge.Evaluate(ctx, r.Eval, r.Checks, idx, premerge.Options{RulesVersion: r.RulesVersion, SourceRoot: dir})
	if err != nil {
		return nil, err
	}
	fs, modelLine := res.Findings, ""
	arch := archmap.Build(idx)
	if r.Assist != nil {
		step("Asking the model", 60)
		fs, modelLine = r.Assist(ctx, idx, dir, arch, fs)
	}
	step("Saving the findings", 97)
	out := &Scan{Repo: r.Repo, Branch: r.Branch, Commit: sha, At: time.Now().UTC(), By: r.By, Files: len(idx.Files), Rules: r.RulesVersion, Model: modelLine, Visibility: r.Visibility, Host: r.Host}
	langs, lines, _, _, contents := codestore.Describe(idx)
	if len(contents) > maxIndexedFiles {
		contents = contents[:maxIndexedFiles]
	}
	out.Languages, out.Lines, out.Indexed = langs, lines, contents
	out.AppliedKnown = true
	for id, ok := range premerge.Applicability(ctx, r.Eval, r.Checks, idx, premerge.Options{}) {
		if ok {
			out.Applied = append(out.Applied, id)
		}
	}
	sort.Strings(out.Applied)
	// The same path and branch on another host is another finding.
	at := r.Branch
	if r.Host != "" {
		at = r.Host + ":" + r.Branch
	}
	if arch != nil {
		for i := range arch.Claims {
			for j, id := range arch.Claims[i].Findings {
				arch.Claims[i].Findings[j] = ID(id, at)
			}
		}
	}
	out.Architecture = arch
	for _, f := range fs {
		f.ID = ID(f.ID, at)
		if r.Host != "" {
			f.Location.Host = r.Host
		}
		f.Location.Branch = r.Branch
		out.Findings = append(out.Findings, f)
	}
	finding.SetSeverity(out.Findings)
	return out, nil
}

// maxIndexedFiles caps how many files a scan's index summary keeps.
const maxIndexedFiles = 2000

// Store keeps the branch scans, newest first, in the engine's state database
// (table branch_scans). A github/branch-scans.json from an older version is
// imported once.
type Store struct {
	db   *state.DB
	err  error
	path string
	mu   sync.Mutex
}

// OpenStore returns the store for dataDir.
func OpenStore(dataDir string) *Store {
	s := &Store{path: filepath.Join(dataDir, "github", "branch-scans.json")}
	s.db, s.err = state.Open(dataDir)
	if s.err == nil {
		_ = s.db.Import("branch_scans", s.path, func(tx *sql.Tx, b []byte) error {
			var all []Scan
			if err := json.Unmarshal(b, &all); err != nil {
				return err
			}
			// The file is newest first; rows are added oldest first so the
			// order they were made in is kept.
			for i := len(all) - 1; i >= 0; i-- {
				if all[i].ID == "" {
					all[i].ID = scanID(all[i])
				}
				if err := insertScan(tx, all[i]); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return s
}

// MaxScans is how many branch scans are kept, newest first. The newest
// scan of a branch scanned within KeepLatestFor is kept even beyond that, so
// scanning many feature branches never pushes out the only scan of main:
// a branch's findings, and the PRI measured from them, stay.
const MaxScans = 50

// KeepLatestFor is how long the newest scan of a branch is kept regardless
// of MaxScans.
const KeepLatestFor = 90 * 24 * time.Hour

// trimScans keeps the MaxScans newest scans and the newest scan of every
// branch (repository, branch and code host, as Key) scanned since keepFrom.
const trimScans = `DELETE FROM branch_scans WHERE
	seq NOT IN (SELECT seq FROM branch_scans ORDER BY at DESC, seq DESC LIMIT ?)
	AND seq NOT IN (SELECT seq FROM (
		SELECT seq, at, ROW_NUMBER() OVER (
			PARTITION BY lower(repo), branch, COALESCE(json_extract(data, '$.host'), '')
			ORDER BY at DESC, seq DESC) AS n
		FROM branch_scans) WHERE n = 1 AND at >= ?)`

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func insertScan(x execer, sc Scan) error {
	b, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	_, err = x.Exec(`INSERT INTO branch_scans(id,repo,branch,at,data) VALUES(?,?,?,?,?)`, sc.ID, sc.Repo, sc.Branch, sc.At.UnixMilli(), string(b))
	return err
}

func (s *Store) load() ([]Scan, error) {
	if s.err != nil {
		return nil, s.err
	}
	rows, err := s.db.Query(`SELECT data FROM branch_scans ORDER BY at DESC, seq DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Scan
	for rows.Next() {
		var d string
		var sc Scan
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(d), &sc); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// Put keeps a scan as a row of its own: scanning a branch again adds a row
// and does not replace the earlier one, so the history of scans stays. Only
// the newest scan of each branch counts as its findings (see Latest). The
// oldest rows go once more than MaxScans are kept.
func (s *Store) Put(sc Scan) error {
	if s.err != nil {
		return s.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sc.ID == "" {
		sc.ID = scanID(sc)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A retry of the same scan replaces itself.
	if _, err := tx.Exec(`DELETE FROM branch_scans WHERE id=?`, sc.ID); err != nil {
		return err
	}
	if err := insertScan(tx, sc); err != nil {
		return err
	}
	if _, err := tx.Exec(trimScans, MaxScans, time.Now().Add(-KeepLatestFor).UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

// scanID names a scan: stable for the same repository, branch, host and
// moment, so rows stored before scans had an id get the same one every time
// they are read.
func scanID(sc Scan) string {
	h := sha256.Sum256([]byte(sc.Repo + "\x00" + sc.Branch + "\x00" + sc.Host + "\x00" + sc.At.UTC().Format(time.RFC3339Nano)))
	return "s-" + hex.EncodeToString(h[:6])
}

// Key is what makes two scans scans of the same branch.
func (sc Scan) Key() string {
	return strings.ToLower(sc.Repo) + "\x00" + sc.Branch + "\x00" + sc.Host
}

func sortNewest(sc []Scan) {
	sort.SliceStable(sc, func(i, j int) bool { return sc[i].At.After(sc[j].At) })
}

// Remove forgets one scan by its id. When it was the newest of its branch,
// the next older scan of that branch becomes the one whose findings count.
func (s *Store) Remove(id string) error {
	if s.err != nil {
		return s.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM branch_scans WHERE id=?`, id)
	return err
}

// RemoveAll forgets every kept scan of repo on host ("" for GitHub): those of
// branch, or of every branch when branch is "". It returns what it removed,
// so the caller can clear what the app kept about their findings.
func (s *Store) RemoveAll(repo, branch, host string) ([]Scan, error) {
	if s.err != nil {
		return nil, s.err
	}
	var gone []Scan
	for _, sc := range s.List() {
		if strings.EqualFold(sc.Repo, repo) && sc.Host == host && (branch == "" || sc.Branch == branch) {
			gone = append(gone, sc)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, sc := range gone {
		if _, err := tx.Exec(`DELETE FROM branch_scans WHERE id=?`, sc.ID); err != nil {
			return nil, err
		}
	}
	return gone, tx.Commit()
}

// List returns every kept scan, newest first, each with an id.
func (s *Store) List() []Scan {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, _ := s.load()
	for i := range all {
		if all[i].ID == "" {
			all[i].ID = scanID(all[i])
		}
	}
	sortNewest(all)
	return all
}

// Latest returns the newest scan of each repository, branch and host, newest
// first. Older scans of a branch are history; their findings are superseded.
func (s *Store) Latest() []Scan {
	seen := map[string]bool{}
	var out []Scan
	for _, sc := range s.List() {
		if seen[sc.Key()] {
			continue
		}
		seen[sc.Key()] = true
		out = append(out, sc)
	}
	return out
}

// Findings returns the findings of the latest scan of every branch.
func (s *Store) Findings() []finding.Finding {
	var out []finding.Finding
	for _, sc := range s.Latest() {
		out = append(out, sc.Findings...)
	}
	return out
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Running is a scan that is going on now. A branch scan takes seconds to
// minutes, so it runs in the background: the page that started it can be
// left, and the scan carries on.
type Running struct {
	Repo   string    `json:"repo"`
	Branch string    `json:"branch"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`
	Assist bool      `json:"assist"`
	// Stage and Pct say what the scan is doing and how far it has got
	// (0 to 100), for the progress window.
	Stage string `json:"stage,omitempty"`
	Pct   int    `json:"pct"`
	// Visibility is "public" or "private".
	Visibility string `json:"visibility,omitempty"`
}
