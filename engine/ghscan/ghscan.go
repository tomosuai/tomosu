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
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/rules"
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
	req, err := http.NewRequestWithContext(ctx, "GET", hosts.API+"/repos/"+repo+"/tarball/"+ref, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return &ghapp.Error{Status: res.StatusCode, Body: string(b)}
	}
	gz, err := gzip.NewReader(io.LimitReader(res.Body, MaxDownload))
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
	Repo     string            `json:"repo"`
	Branch   string            `json:"branch"`
	Commit   string            `json:"commit,omitempty"`
	At       time.Time         `json:"at"`
	By       string            `json:"by,omitempty"`
	Files    int               `json:"files"`
	Findings []finding.Finding `json:"findings"`
	Rules    string            `json:"rules"`
	// Model is what model assist did on this scan, or "" when the scan was
	// rules only. The page shows it, so a scan that quietly ran without the
	// model cannot be mistaken for one that ran with it.
	Model string `json:"model,omitempty"`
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
	// It returns the findings to keep and one line describing what it did.
	Assist func(ctx context.Context, idx *indexer.Index, root string, fs []finding.Finding) ([]finding.Finding, string)
}

// Run downloads the branch, runs the checks and deletes the code.
func Run(ctx context.Context, r Request) (*Scan, error) {
	if r.Repo == "" || r.Branch == "" {
		return nil, errors.New("choose a repository and a branch")
	}
	sha, err := Head(ctx, r.Hosts, r.Token, r.Repo, r.Branch)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "branch-scan-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := Download(ctx, r.Hosts, r.Token, r.Repo, sha, dir); err != nil {
		return nil, err
	}
	idx, err := premerge.IndexRepo(ctx, dir, premerge.IndexOptions{Repo: r.Repo, Commit: sha})
	if err != nil {
		return nil, err
	}
	res, err := premerge.Evaluate(ctx, r.Eval, r.Checks, idx, premerge.Options{RulesVersion: r.RulesVersion, SourceRoot: dir})
	if err != nil {
		return nil, err
	}
	fs, modelLine := res.Findings, ""
	if r.Assist != nil {
		fs, modelLine = r.Assist(ctx, idx, dir, fs)
	}
	out := &Scan{Repo: r.Repo, Branch: r.Branch, Commit: sha, At: time.Now().UTC(), By: r.By, Files: len(idx.Files), Rules: r.RulesVersion, Model: modelLine}
	for _, f := range fs {
		f.ID = ID(f.ID, r.Branch)
		f.Location.Branch = r.Branch
		out.Findings = append(out.Findings, f)
	}
	finding.SetSeverity(out.Findings)
	return out, nil
}

// Store keeps the latest scan of each repository and branch in the data
// folder (github/branch-scans.json).
type Store struct {
	path string
	mu   sync.Mutex
}

// OpenStore returns the store for dataDir.
func OpenStore(dataDir string) *Store {
	return &Store{path: filepath.Join(dataDir, "github", "branch-scans.json")}
}

// MaxScans is how many branch scans are kept.
const MaxScans = 50

func (s *Store) load() ([]Scan, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Scan
	return out, json.Unmarshal(b, &out)
}

func (s *Store) save(sc []Scan) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Put keeps a scan, replacing the earlier scan of the same branch.
func (s *Store) Put(sc Scan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return err
	}
	out := []Scan{sc}
	for _, o := range all {
		if o.Repo != sc.Repo || o.Branch != sc.Branch {
			out = append(out, o)
		}
	}
	if len(out) > MaxScans {
		out = out[:MaxScans]
	}
	return s.save(out)
}

// Remove forgets a branch's scan.
func (s *Store) Remove(repo, branch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return err
	}
	var out []Scan
	for _, o := range all {
		if o.Repo != repo || o.Branch != branch {
			out = append(out, o)
		}
	}
	return s.save(out)
}

// List returns the scans, newest first.
func (s *Store) List() []Scan {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, _ := s.load()
	sort.SliceStable(all, func(i, j int) bool { return all[i].At.After(all[j].At) })
	return all
}

// Findings returns the findings of every kept scan.
func (s *Store) Findings() []finding.Finding {
	var out []finding.Finding
	for _, sc := range s.List() {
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
}
