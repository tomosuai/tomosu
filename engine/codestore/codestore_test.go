package codestore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/indexer"
)

func write(t *testing.T, dir, name string, idx indexer.Index, mod time.Time) {
	t.Helper()
	idx.SchemaVersion = indexer.SchemaVersion
	b, _ := json.Marshal(idx)
	p := filepath.Join(dir, name)
	os.WriteFile(p, b, 0o644)
	os.Chtimes(p, mod, mod)
}

func TestResolve(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write(t, dir, "shop-old.json", indexer.Index{Repo: "github.com/acme/shop", Commit: "1111111aaaa", Version: "1.4.0"}, now.Add(-time.Hour))
	write(t, dir, "shop-new.json", indexer.Index{Repo: "github.com/acme/shop", Commit: "2222222bbbb"}, now)
	write(t, dir, "mono.json", indexer.Index{Repo: "github.com/acme/monorepo", Commit: "3333333", Services: []string{"payments", "ledger"}}, now)
	os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644)
	s := Open(dir, map[string]string{"web": "github.com/acme/shop"})
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		svc, ver, wantCommit, match string
	}{
		{"shop", "1111111", "1111111aaaa", "commit"},
		{"shop", "v1.4.0", "1111111aaaa", "version"},
		{"shop", "latest", "2222222bbbb", "latest"},
		{"shop", "", "2222222bbbb", "latest"},
		{"payments", "3333333", "3333333", "commit"},
		{"web", "2222222", "2222222bbbb", "commit"},
	}
	for _, c := range cases {
		r := s.Resolve(c.svc, c.ver)
		if r.Entry == nil || r.Entry.Commit != c.wantCommit || r.Match != c.match {
			t.Errorf("%s@%s: %+v", c.svc, c.ver, r)
		}
		if c.match == "latest" && r.Factor >= 1 {
			t.Errorf("%s@%s: latest must lower confidence", c.svc, c.ver)
		}
	}
	// Never guess: an unknown service gets no index even though indexes exist.
	if r := s.Resolve("checkout-worker", "1111111"); r.Entry != nil {
		t.Errorf("guessed %+v", r.Entry)
	}
	if sum := s.Summary(); len(sum.Indexes) != 3 || sum.Errors["broken.json"] == "" {
		t.Errorf("summary %+v", sum)
	}
}
