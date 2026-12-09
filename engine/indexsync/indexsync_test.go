// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexsync

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexpack"
	"github.com/tomosuai/tomosu/engine/objstore"
)

func idx(repo, commit string) *indexer.Index {
	return &indexer.Index{SchemaVersion: indexer.SchemaVersion, Repo: repo, Commit: commit,
		Files: []indexer.File{{Path: "a.py", Language: "python", Facts: map[string]any{}, Sites: []indexer.Site{}}}}
}

func packages(t *testing.T, dir string, at time.Time, specs ...[2]string) {
	t.Helper()
	for i, s := range specs {
		if _, _, err := indexpack.Write(dir, idx(s[0], s[1]), nil, "test", at.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
}

// flaky fails the first n Puts.
type flaky struct {
	objstore.Store
	n     int32
	calls int32
	err   error
}

func (f *flaky) Put(ctx context.Context, k string, d []byte, ct string) error {
	atomic.AddInt32(&f.calls, 1)
	if atomic.AddInt32(&f.n, -1) >= 0 {
		return f.err
	}
	return f.Store.Put(ctx, k, d, ct)
}

func noSleep(time.Duration) {}

func TestPushBatchIsIdempotentAndRetries(t *testing.T) {
	src := t.TempDir()
	packages(t, src, time.Now(), [2]string{"github.com/acme/shop", "1111111111111"}, [2]string{"github.com/acme/pay", "2222222222222"})
	// A plain JSON index is packed on the way.
	b, _ := json.Marshal(idx("github.com/acme/web", "3333333333333"))
	os.WriteFile(filepath.Join(src, "web.json"), b, 0o644)
	pkgs, err := Collect([]string{src}, "test")
	if err != nil || len(pkgs) != 3 {
		t.Fatalf("Collect = %d, %v", len(pkgs), err)
	}
	bucket := objstore.NewDir(t.TempDir())
	st := &flaky{Store: bucket, n: 2, err: errors.New("503 slow down")}
	r := Push(context.Background(), st, pkgs, PushOptions{Concurrency: 2, Sleep: noSleep})
	if r.Uploaded != 3 || r.Failed != 0 {
		t.Fatalf("push = %+v", r)
	}
	objs, _ := bucket.List(context.Background(), "")
	if len(objs) != 6 {
		t.Fatalf("bucket has %d objects", len(objs))
	}
	// Rebuilt packages of the same commits (new creation time) are unchanged.
	again := t.TempDir()
	packages(t, again, time.Now().Add(time.Hour), [2]string{"github.com/acme/shop", "1111111111111"})
	pk2, _ := Collect([]string{again}, "test")
	r = Push(context.Background(), bucket, pk2, PushOptions{Sleep: noSleep})
	if r.Unchanged != 1 || r.Uploaded != 0 {
		t.Fatalf("second push = %+v", r)
	}
	// Auth errors are not retried.
	deny := &flaky{Store: bucket, n: 100, err: objstore.ErrAuth}
	r = Push(context.Background(), deny, pk2, PushOptions{Force: true, Sleep: noSleep})
	if r.Failed != 1 || deny.calls != 1 {
		t.Fatalf("auth failure: %+v after %d calls", r, deny.calls)
	}
	// Persistent errors give up after the configured attempts.
	down := &flaky{Store: bucket, n: 100, err: errors.New("timeout")}
	r = Push(context.Background(), down, pk2, PushOptions{Force: true, Attempts: 3, Sleep: noSleep})
	if r.Failed != 1 || down.calls != 3 {
		t.Fatalf("persistent failure: %+v after %d calls", r, down.calls)
	}
}

func TestCollectRefusesBrokenPackages(t *testing.T) {
	src := t.TempDir()
	packages(t, src, time.Now(), [2]string{"r", "1111111"})
	gz, _ := filepath.Glob(filepath.Join(src, "*.json.gz"))
	os.WriteFile(gz[0], []byte("not gzip"), 0o644)
	if _, err := Collect([]string{src}, "t"); err == nil {
		t.Fatal("broken package collected")
	}
}

func TestPullVerifiesRetainsAndFeedsTheEngine(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	packages(t, src, base, [2]string{"github.com/acme/shop", "1111111111111"}, [2]string{"github.com/acme/shop", "2222222222222"},
		[2]string{"github.com/acme/shop", "3333333333333"}, [2]string{"github.com/acme/pay", "4444444444444"})
	bucket := objstore.NewDir(t.TempDir())
	pkgs, _ := Collect([]string{src}, "t")
	Push(ctx, bucket, pkgs, PushOptions{Sleep: noSleep})
	// A tampered upload in the bucket.
	evil := idx("github.com/acme/evil", "5555555555555")
	data, m, _ := indexpack.Pack(evil, nil, "t", base)
	mb, _ := m.Encode()
	data[len(data)-3] ^= 0xff
	bucket.Put(ctx, m.Data.Name, data, "")
	bucket.Put(ctx, "acme-evil@555555555555.manifest.json", mb, "")

	dir := t.TempDir()
	p := NewPuller(bucket, PullOptions{Dir: dir, Keep: 2, Now: func() time.Time { return base.Add(time.Hour) }})
	r := p.Pull(ctx)
	if len(r.Downloaded) != 4 || len(r.Rejected) != 1 || r.Error != "" {
		t.Fatalf("pull = %+v", r)
	}
	if len(r.Removed) != 1 || r.Removed[0] != "acme-shop@111111111111" {
		t.Errorf("retention removed %v", r.Removed)
	}
	if _, err := os.Stat(filepath.Join(dir, "acme-evil@555555555555.manifest.json")); err == nil {
		t.Error("tampered package reached the index folder")
	}
	// The engine's store loads what was pulled.
	cs := codestore.Open(dir, nil)
	cs.Reload()
	if sum := cs.Summary(); len(sum.Indexes) != 3 || len(sum.Errors) != 0 {
		t.Fatalf("codestore = %+v", sum)
	}
	// Nothing new: the next poll downloads nothing and keeps the rejection.
	r = p.Pull(ctx)
	if len(r.Downloaded) != 0 || len(r.Rejected) != 1 {
		t.Fatalf("second pull = %+v", r)
	}
}

func TestPullRequiresSignatures(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	packages(t, src, time.Now(), [2]string{"r", "1111111"})
	bucket := objstore.NewDir(t.TempDir())
	pkgs, _ := Collect([]string{src}, "t")
	Push(ctx, bucket, pkgs, PushOptions{Sleep: noSleep})
	p := NewPuller(bucket, PullOptions{Dir: t.TempDir(), Verify: indexpack.Options{RequireSigned: true}})
	if r := p.Pull(ctx); len(r.Downloaded) != 0 || len(r.Rejected) != 1 {
		t.Fatalf("unsigned pull = %+v", r)
	}
}

// blippy fails every Get while down is set, like a network blip.
type blippy struct {
	objstore.Store
	down bool
}

func (f *blippy) Get(ctx context.Context, key string, max int64) ([]byte, error) {
	if f.down {
		return nil, errors.New("connection reset by peer")
	}
	return f.Store.Get(ctx, key, max)
}

// Review C1: a failed download is not marked as seen. It is retried after a
// wait that grows, even though the package (ETag and size) is unchanged.
func TestPullRetriesFailedDownloads(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	packages(t, src, base, [2]string{"github.com/acme/shop", "1111111111111"})
	bucket := &blippy{Store: objstore.NewDir(t.TempDir())}
	pkgs, _ := Collect([]string{src}, "t")
	Push(ctx, bucket.Store, pkgs, PushOptions{Sleep: noSleep})
	clock := base
	p := NewPuller(bucket, PullOptions{Dir: t.TempDir(), Keep: 2, Now: func() time.Time { return clock }})
	bucket.down = true
	if r := p.Pull(ctx); len(r.Downloaded) != 0 || len(r.Rejected) != 1 {
		t.Fatalf("while down: %+v", r)
	}
	bucket.down = false
	clock = clock.Add(30 * time.Second) // within the first wait: not tried yet
	if r := p.Pull(ctx); len(r.Downloaded) != 0 || len(r.Rejected) != 1 {
		t.Fatalf("too soon: %+v", r)
	}
	clock = clock.Add(time.Minute)
	if r := p.Pull(ctx); len(r.Downloaded) != 1 || len(r.Rejected) != 0 {
		t.Fatalf("after the wait the package must be downloaded: %+v", r)
	}
}

func TestRetryWait(t *testing.T) {
	for n, want := range map[int]time.Duration{1: time.Minute, 2: 2 * time.Minute, 3: 4 * time.Minute, 7: time.Hour, 20: time.Hour} {
		if got := retryWait(n); got != want {
			t.Errorf("retryWait(%d) = %s, want %s", n, got, want)
		}
	}
}
