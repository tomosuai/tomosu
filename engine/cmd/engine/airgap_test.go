// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/install"
	"github.com/tomosuai/tomosu/engine/internal/testbundle"
	"github.com/tomosuai/tomosu/engine/registry"
)

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ce codeError
	if errors.As(err, &ce) {
		return ce.code
	}
	return 1
}

func publishTo(t *testing.T, dir string, k *testbundle.Key, o testbundle.Options) string {
	t.Helper()
	data, sig := testbundle.Make(t, k, o)
	name := filepath.Join(dir, "rules-"+string(o.Channel)+"-"+o.Version+".json")
	os.WriteFile(name, data, 0o644)
	os.WriteFile(name+".sig", sig, 0o644)
	return name
}

// copyAll stands in for whatever crosses the air gap (rsync, a diode, USB).
// It copies the manifest last, like the documented scripts do.
func copyAll(t *testing.T, from, to string) {
	t.Helper()
	ents, _ := os.ReadDir(from)
	var last []string
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if strings.HasSuffix(e.Name(), ".transfer.json") {
			last = append(last, e.Name())
			continue
		}
		b, _ := os.ReadFile(filepath.Join(from, e.Name()))
		os.WriteFile(filepath.Join(to, e.Name()), b, 0o644)
	}
	for _, n := range last {
		b, _ := os.ReadFile(filepath.Join(from, n))
		os.WriteFile(filepath.Join(to, n), b, 0o644)
	}
}

// Hard requirement 1: both directions run unattended, with exit codes a
// scheduler can act on.
func TestAutomatedPullTransferWatch(t *testing.T) {
	k := testbundle.NewKey(t, t.TempDir())
	reg := t.TempDir()
	publishTo(t, reg, k, testbundle.Options{Channel: bundle.ChannelCommunity, Version: "2026.11.0", CreatedAt: time.Now().Add(-time.Hour)})
	srv := httptest.NewServer(registry.DirHandler(reg, "tok-tok-tok-tok-tok"))
	defer srv.Close()

	// Connected side.
	outbox := filepath.Join(t.TempDir(), "outbox")
	out, err := cli(t, "rules", "pull", "--registry", srv.URL, "--channel", "community", "--out", outbox, "--trust", k.PubPath, "--json")
	if exitCode(err) != 0 {
		t.Fatalf("pull: %v %s", err, out)
	}
	var pr registry.PullResult
	if err := json.Unmarshal([]byte(out), &pr); err != nil || pr.Status != registry.PullNew {
		t.Fatalf("pull json: %v %s", err, out)
	}
	if _, err := cli(t, "rules", "pull", "--registry", srv.URL, "--out", outbox); exitCode(err) != exitUpToDate {
		t.Fatalf("second pull: want exit %d, got %v", exitUpToDate, err)
	}
	// Bad token: distinct exit code.
	tokFile := filepath.Join(t.TempDir(), "tok")
	os.WriteFile(tokFile, []byte("wrong\n"), 0o600)
	if _, err := cli(t, "rules", "pull", "--registry", srv.URL, "--channel", "pro", "--license-file", tokFile, "--out", outbox); exitCode(err) != exitAuth {
		t.Fatalf("bad token: want exit %d, got %v", exitAuth, err)
	}

	// Cross the gap.
	data := t.TempDir()
	inbox := filepath.Join(data, "inbox")
	os.MkdirAll(inbox, 0o755)
	copyAll(t, outbox, inbox)

	// Air-gapped side.
	out, err = cli(t, "rules", "watch", "--once", "--data-dir", data, "--trust", k.PubPath)
	if exitCode(err) != 0 || !strings.Contains(out, "installed") {
		t.Fatalf("watch: %v %s", err, out)
	}
	out, err = cli(t, "rules", "status", "--data-dir", data, "--json")
	var st install.Status
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.Active.Version != "2026.11.0" || st.Active.Source != "inbox" {
		t.Fatalf("status: %v %s", err, out)
	}
	// Nothing new: exit 10.
	if _, err := cli(t, "rules", "watch", "--once", "--data-dir", data, "--trust", k.PubPath); exitCode(err) != exitUpToDate {
		t.Fatalf("empty inbox: %v", err)
	}
}

// Hard requirement 2: manual import from the command line, with the same
// verification as the automated path.
func TestManualImport(t *testing.T) {
	k := testbundle.NewKey(t, t.TempDir())
	src := t.TempDir()
	data := t.TempDir()
	v1 := publishTo(t, src, k, testbundle.Options{Channel: bundle.ChannelCommunity, Version: "v1", CreatedAt: time.Now().Add(-48 * time.Hour)})
	v2 := publishTo(t, src, k, testbundle.Options{Channel: bundle.ChannelCommunity, Version: "v2", CreatedAt: time.Now().Add(-time.Hour)})

	flags := []string{"--data-dir", data, "--trust", k.PubPath}
	if out, err := cli(t, append(append([]string{"rules", "import"}, flags...), v2)...); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := cli(t, append(append([]string{"rules", "import"}, flags...), v2)...); exitCode(err) != exitUpToDate {
		t.Fatalf("again: %v", err)
	}
	out, err := cli(t, append(append([]string{"rules", "import"}, flags...), v1)...)
	if exitCode(err) != exitRejected || !strings.Contains(out, "downgrade") {
		t.Fatalf("downgrade: %v %s", err, out)
	}
	if _, err := cli(t, append(append([]string{"rules", "import", "--allow-downgrade"}, flags...), v1)...); err != nil {
		t.Fatalf("allowed downgrade: %v", err)
	}
	if out, err := cli(t, append([]string{"rules", "rollback"}, flags...)...); err != nil || !strings.Contains(out, "v2") {
		t.Fatalf("rollback: %v %s", err, out)
	}

	b, _ := os.ReadFile(v2)
	os.WriteFile(v2, bytes.Replace(b, []byte("candidate"), []byte("active   "), 1), 0o644)
	out, err = cli(t, append(append([]string{"rules", "import", "--json"}, flags...), v2)...)
	if exitCode(err) != exitRejected || !strings.Contains(out, "does not match") {
		t.Fatalf("tampered: %v %s", err, out)
	}
}

// A pulled set can also be imported by hand by naming its manifest or the
// folder, which adds the checksum check.
func TestManualImportOfTransferSet(t *testing.T) {
	k := testbundle.NewKey(t, t.TempDir())
	reg := t.TempDir()
	publishTo(t, reg, k, testbundle.Options{Channel: bundle.ChannelCommunity, Version: "v1", CreatedAt: time.Now()})
	srv := httptest.NewServer(registry.DirHandler(reg, ""))
	defer srv.Close()
	outbox := t.TempDir()
	if _, err := cli(t, "rules", "pull", "--registry", srv.URL, "--out", outbox); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	out, err := cli(t, "rules", "import", "--data-dir", data, "--trust", k.PubPath, filepath.Join(outbox, "rules-community-v1.json.transfer.json"))
	if err != nil || !strings.Contains(out, "installed") {
		t.Fatalf("%v %s", err, out)
	}
	// Folder import of the same set: already current.
	if _, err := cli(t, "rules", "import", "--data-dir", data, "--trust", k.PubPath, outbox); exitCode(err) != exitUpToDate {
		t.Fatalf("folder: %v", err)
	}
}
