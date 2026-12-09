// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package indexsync moves packaged code indexes between CI and the running
// engine through the customer's own storage (objstore): Push uploads a
// batch of packages from CI, Pull brings new ones into the engine's index
// folder. Both are idempotent, so they can run on every commit or on a
// timer, and both verify packages with indexpack before anything is used.
package indexsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexpack"
	"github.com/tomosuai/tomosu/engine/objstore"
)

// Package is one index package on local disk.
type Package struct {
	Stem     string
	Manifest []byte
	Data     []byte
	Info     *indexpack.Manifest
	Source   string // the path it was found at
}

// Collect finds the packages under the given paths: manifests, folders of
// packages, or plain .json indexes (packed on the fly, so storage only ever
// holds verifiable packages).
func Collect(paths []string, generator string) ([]Package, error) {
	var out []Package
	seen := map[string]bool{}
	add := func(p Package) {
		if !seen[p.Stem] {
			seen[p.Stem] = true
			out = append(out, p)
		}
	}
	for _, root := range paths {
		fi, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		var files []string
		if fi.IsDir() {
			err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() && indexpack.IsIndexFile(p) {
					files = append(files, p)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		} else {
			files = []string{root}
		}
		sort.Strings(files)
		for _, f := range files {
			switch {
			case indexpack.IsManifest(f):
				p, err := readPackage(f)
				if err != nil {
					return nil, err
				}
				add(p)
			case strings.HasSuffix(f, indexpack.DataExt):
				if _, err := os.Stat(strings.TrimSuffix(f, indexpack.DataExt) + indexpack.ManifestExt); err == nil {
					continue // collected through its manifest
				}
				return nil, fmt.Errorf("%s has no manifest; rebuild it with `index --pack`", f)
			default: // plain JSON index
				idx, _, err := indexpack.Load(f, indexpack.Options{})
				if err != nil {
					return nil, fmt.Errorf("%s: %w", f, err)
				}
				p, err := packIndex(idx, generator, f)
				if err != nil {
					return nil, err
				}
				add(p)
			}
		}
	}
	return out, nil
}

func readPackage(manifestPath string) (Package, error) {
	mb, err := os.ReadFile(manifestPath)
	if err != nil {
		return Package{}, err
	}
	m, err := indexpack.ParseManifest(mb)
	if err != nil {
		return Package{}, fmt.Errorf("%s: %w", manifestPath, err)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(manifestPath), m.Data.Name))
	if err != nil {
		return Package{}, err
	}
	// Check locally before sending: never upload a broken package.
	if _, err := indexpack.Open(data, m, indexpack.Options{}); err != nil {
		return Package{}, fmt.Errorf("%s: %w", manifestPath, err)
	}
	return Package{Stem: strings.TrimSuffix(m.Data.Name, indexpack.DataExt), Manifest: mb, Data: data, Info: m, Source: manifestPath}, nil
}

func packIndex(idx *indexer.Index, generator, src string) (Package, error) {
	data, m, err := indexpack.Pack(idx, nil, generator, time.Now())
	if err != nil {
		return Package{}, err
	}
	mb, err := m.Encode()
	if err != nil {
		return Package{}, err
	}
	return Package{Stem: strings.TrimSuffix(m.Data.Name, indexpack.DataExt), Manifest: mb, Data: data, Info: m, Source: src}, nil
}

// PushOptions tune a batch upload.
type PushOptions struct {
	Concurrency int           // parallel uploads (default 4)
	Attempts    int           // tries per object (default 5)
	Backoff     time.Duration // first retry delay, doubled each time (default 500ms)
	Force       bool          // upload even when the same package is already stored
	Sleep       func(time.Duration)
}

// Outcome is what happened to one package.
type Outcome struct {
	Stem    string `json:"stem"`
	Repo    string `json:"repo,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Status  string `json:"status"` // uploaded, unchanged, failed
	Bytes   int64  `json:"bytes"`
	Error   string `json:"error,omitempty"`
	Attempt int    `json:"attempts,omitempty"`
}

// Result summarises a push.
type Result struct {
	Store     string    `json:"store"`
	Uploaded  int       `json:"uploaded"`
	Unchanged int       `json:"unchanged"`
	Failed    int       `json:"failed"`
	Bytes     int64     `json:"bytes"`
	Packages  []Outcome `json:"packages"`
}

// Push uploads packages, each data file before its manifest, so a reader
// that sees a manifest always finds its data. A package whose manifest is
// already stored byte-for-byte is skipped.
func Push(ctx context.Context, st objstore.Store, pkgs []Package, o PushOptions) Result {
	if o.Concurrency <= 0 {
		o.Concurrency = 4
	}
	if o.Attempts <= 0 {
		o.Attempts = 5
	}
	if o.Backoff <= 0 {
		o.Backoff = 500 * time.Millisecond
	}
	if o.Sleep == nil {
		o.Sleep = func(d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}
	res := Result{Store: st.String(), Packages: make([]Outcome, len(pkgs))}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < o.Concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				res.Packages[i] = pushOne(ctx, st, pkgs[i], o)
			}
		}()
	}
	for i := range pkgs {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	for _, p := range res.Packages {
		switch p.Status {
		case "uploaded":
			res.Uploaded++
			res.Bytes += p.Bytes
		case "unchanged":
			res.Unchanged++
		default:
			res.Failed++
		}
	}
	return res
}

func pushOne(ctx context.Context, st objstore.Store, p Package, o PushOptions) Outcome {
	out := Outcome{Stem: p.Stem, Repo: p.Info.Repo, Commit: p.Info.Commit}
	mkey := p.Stem + indexpack.ManifestExt
	if !o.Force {
		if cur, err := st.Get(ctx, mkey, 1<<20); err == nil && bytes.Equal(sameManifest(cur), sameManifest(p.Manifest)) {
			if obj, err := st.Stat(ctx, p.Info.Data.Name); err == nil && obj.Size == p.Info.Data.Size {
				out.Status = "unchanged"
				return out
			}
		}
	}
	attempts := 0
	try := func(key string, data []byte, ct string) error {
		var err error
		delay := o.Backoff
		for a := 1; a <= o.Attempts; a++ {
			attempts++
			if err = st.Put(ctx, key, data, ct); err == nil || errors.Is(err, objstore.ErrAuth) || ctx.Err() != nil {
				return err
			}
			if a < o.Attempts {
				o.Sleep(delay + time.Duration(rand.Int63n(int64(delay)/2+1)))
				delay *= 2
			}
		}
		return err
	}
	if err := try(p.Info.Data.Name, p.Data, "application/gzip"); err != nil {
		out.Status, out.Error, out.Attempt = "failed", err.Error(), attempts
		return out
	}
	if err := try(mkey, p.Manifest, "application/json"); err != nil {
		out.Status, out.Error, out.Attempt = "failed", err.Error(), attempts
		return out
	}
	out.Status, out.Bytes, out.Attempt = "uploaded", int64(len(p.Data)+len(p.Manifest)), attempts
	return out
}

// sameManifest drops the creation time, so rebuilding the same commit
// (same data digest, same signature) counts as unchanged.
func sameManifest(b []byte) []byte {
	m, err := indexpack.ParseManifest(b)
	if err != nil {
		return b
	}
	m.Created = ""
	enc, _ := m.Encode()
	return enc
}

// --- pull ---

// PullOptions configure the engine side.
type PullOptions struct {
	Dir    string            // the engine's index folder
	Verify indexpack.Options // signature policy
	Keep   int               // packages kept per repository (0 = all)
	MaxAge time.Duration     // drop packages older than this (0 = never)
	Now    func() time.Time
}

// PullResult reports one pull.
type PullResult struct {
	Store      string            `json:"store"`
	Downloaded []string          `json:"downloaded"`
	Unchanged  int               `json:"unchanged"`
	Rejected   map[string]string `json:"rejected,omitempty"`
	Removed    []string          `json:"removed,omitempty"`
	Error      string            `json:"error,omitempty"`
	At         time.Time         `json:"at"`
}

// Puller copies new packages from storage into the index folder. It keeps
// what it saw (by ETag) so a poll only downloads what changed, and remembers
// failed packages so a bad upload is retried with growing waits (one
// minute, doubling up to an hour) rather than on every poll or never again.
type Puller struct {
	Store objstore.Store
	Opts  PullOptions

	mu       sync.Mutex
	seen     map[string]string // manifest key -> ETag already handled
	rejected map[string]string // manifest key -> reason
	retry    map[string]retryState
	last     PullResult
}

// NewPuller returns a Puller.
func NewPuller(st objstore.Store, o PullOptions) *Puller {
	return &Puller{Store: st, Opts: o, seen: map[string]string{}, rejected: map[string]string{}, retry: map[string]retryState{}}
}

// retryState is a package whose last download or check failed: it is tried
// again at next, or at once when it changes (another ETag or size).
type retryState struct {
	tag      string
	attempts int
	next     time.Time
}

// retryWait is how long to wait after the n-th failure in a row.
func retryWait(n int) time.Duration {
	d := time.Minute
	for i := 1; i < n && d < time.Hour; i++ {
		d *= 2
	}
	if d > time.Hour {
		d = time.Hour
	}
	return d
}

// Last returns the most recent result.
func (p *Puller) Last() PullResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

// Pull runs once.
func (p *Puller) Pull(ctx context.Context) PullResult {
	now := time.Now
	if p.Opts.Now != nil {
		now = p.Opts.Now
	}
	res := PullResult{Store: p.Store.String(), Downloaded: []string{}, Rejected: map[string]string{}, At: now()}
	defer func() {
		p.mu.Lock()
		p.last = res
		p.mu.Unlock()
	}()
	if err := os.MkdirAll(p.Opts.Dir, 0o755); err != nil {
		res.Error = err.Error()
		return res
	}
	objs, err := p.Store.List(ctx, "")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	for _, o := range objs {
		if !indexpack.IsManifest(o.Key) || strings.Contains(o.Key, "/") {
			continue
		}
		tag := o.ETag + "|" + fmt.Sprint(o.Size)
		p.mu.Lock()
		done := p.seen[o.Key] == tag
		rs, failed := p.retry[o.Key]
		p.mu.Unlock()
		if done {
			res.Unchanged++
			continue
		}
		if failed && rs.tag == tag && now().Before(rs.next) {
			continue // failed before; its reason is reported below
		}
		stem, err := p.fetch(ctx, o.Key)
		p.mu.Lock()
		if err != nil {
			// Only a package that was processed is marked as seen: a failure
			// (often a network blip) is retried later (review C1).
			n := 1
			if failed && rs.tag == tag {
				n = rs.attempts + 1
			}
			p.retry[o.Key] = retryState{tag: tag, attempts: n, next: now().Add(retryWait(n))}
			p.rejected[o.Key] = err.Error()
			res.Rejected[o.Key] = err.Error()
		} else {
			p.seen[o.Key] = tag
			delete(p.retry, o.Key)
			delete(p.rejected, o.Key)
			if stem != "" {
				res.Downloaded = append(res.Downloaded, stem)
			} else {
				res.Unchanged++
			}
		}
		p.mu.Unlock()
	}
	p.mu.Lock()
	for k, v := range p.rejected {
		res.Rejected[k] = v
	}
	p.mu.Unlock()
	res.Removed = p.retain(now())
	return res
}

// fetch downloads and verifies one package; it returns "" when the local
// copy is already identical.
func (p *Puller) fetch(ctx context.Context, mkey string) (string, error) {
	mb, err := p.Store.Get(ctx, mkey, 1<<20)
	if err != nil {
		return "", err
	}
	m, err := indexpack.ParseManifest(mb)
	if err != nil {
		return "", err
	}
	stem := strings.TrimSuffix(m.Data.Name, indexpack.DataExt)
	if stem+indexpack.ManifestExt != mkey {
		return "", fmt.Errorf("manifest %s names data %s", mkey, m.Data.Name)
	}
	localM := filepath.Join(p.Opts.Dir, mkey)
	if cur, err := os.ReadFile(localM); err == nil {
		if lm, err := indexpack.ParseManifest(cur); err == nil && lm.Data.SHA256 == m.Data.SHA256 {
			if _, err := os.Stat(filepath.Join(p.Opts.Dir, m.Data.Name)); err == nil {
				return "", nil
			}
		}
	}
	data, err := p.Store.Get(ctx, m.Data.Name, m.Data.Size+1)
	if err != nil {
		return "", fmt.Errorf("data %s: %w", m.Data.Name, err)
	}
	// Verify before it reaches the index folder: the engine never sees a
	// package that fails its digest or signature policy.
	if _, err := indexpack.Open(data, m, p.Opts.Verify); err != nil {
		return "", err
	}
	if err := writeAtomic(filepath.Join(p.Opts.Dir, m.Data.Name), data); err != nil {
		return "", err
	}
	if err := writeAtomic(localM, mb); err != nil {
		return "", err
	}
	return stem, nil
}

// retain applies Keep and MaxAge to the local folder.
func (p *Puller) retain(now time.Time) []string {
	if p.Opts.Keep <= 0 && p.Opts.MaxAge <= 0 {
		return nil
	}
	type local struct {
		stem    string
		repo    string
		created time.Time
	}
	byRepo := map[string][]local{}
	ms, _ := filepath.Glob(filepath.Join(p.Opts.Dir, "*"+indexpack.ManifestExt))
	for _, mp := range ms {
		b, err := os.ReadFile(mp)
		if err != nil {
			continue
		}
		m, err := indexpack.ParseManifest(b)
		if err != nil {
			continue
		}
		created, _ := time.Parse(time.RFC3339, m.Created)
		byRepo[m.Repo] = append(byRepo[m.Repo], local{strings.TrimSuffix(m.Data.Name, indexpack.DataExt), m.Repo, created})
	}
	var removed []string
	for _, ls := range byRepo {
		sort.Slice(ls, func(i, j int) bool { return ls[i].created.After(ls[j].created) })
		for i, l := range ls {
			old := p.Opts.MaxAge > 0 && now.Sub(l.created) > p.Opts.MaxAge && i > 0 // always keep the newest
			if (p.Opts.Keep > 0 && i >= p.Opts.Keep) || old {
				os.Remove(filepath.Join(p.Opts.Dir, l.stem+indexpack.ManifestExt))
				os.Remove(filepath.Join(p.Opts.Dir, l.stem+indexpack.DataExt))
				removed = append(removed, l.stem)
			}
		}
	}
	sort.Strings(removed)
	return removed
}

// Run pulls every interval until ctx ends, calling after (if set) after each
// pull.
func (p *Puller) Run(ctx context.Context, interval time.Duration, after func(PullResult)) {
	for {
		r := p.Pull(ctx)
		if after != nil {
			after(r)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o644)
	}
	if werr != nil {
		os.Remove(tmp.Name())
		return werr
	}
	return os.Rename(tmp.Name(), path)
}

// Digest is a short content id for messages.
func Digest(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:6])
}
