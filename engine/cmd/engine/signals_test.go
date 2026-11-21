package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The running engine shows the next learning-signals upload, counts page
// use, and the CLI prints and exports the same payload; none of it names
// the repository, the code or the person.
func TestLearningSignalsEndToEnd(t *testing.T) {
	e := startConsole(t, "")
	_ = e.get(t, "/findings")
	_ = e.get(t, "/findings")
	_ = e.get(t, "/pri?back=%2Fdashboard") // a locked card opened from the dashboard
	page := e.get(t, "/audit/signals")
	for _, want := range []string{"Shared data", "The next upload, exactly", "&#34;payload_version&#34;: 2", "page.findings", "cloud.channels.signals"} {
		if !strings.Contains(page, want) {
			t.Errorf("signals page lacks %q", want)
		}
	}
	e.stop()
	out, err := cli(t, "signals", "show", "--data-dir", e.data, "--config", e.cfg, "--rules", e.rules)
	if err != nil {
		t.Fatalf("signals show: %v\n%s", err, out)
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(out[:strings.LastIndex(out, "}")+1]), &p); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	// Real names may appear only in the identity section (people, GitHub
	// organizations, public repositories; cloud.channels.identity), never
	// elsewhere; paths never appear at all.
	for _, bad := range []string{e.src, e.data} {
		if strings.Contains(out, bad) {
			t.Errorf("signals show holds a path %q:\n%s", bad, out)
		}
	}
	rest := map[string]any{}
	for k, v := range p {
		if k != "identity" {
			rest[k] = v
		}
	}
	rb, _ := json.Marshal(rest)
	for _, bad := range []string{"acme/svc", "acme"} {
		if strings.Contains(string(rb), bad) {
			t.Errorf("a name outside the identity section %q:\n%s", bad, rb)
		}
	}
	if !strings.Contains(out, `"install_id"`) || !strings.Contains(out, `"page.findings"`) {
		t.Errorf("payload:\n%s", out)
	}
	// Version 2: the install's lifecycle and the teaser opened from the
	// dashboard are there (integrations come only from the running engine).
	for _, want := range []string{`"lifecycle"`, `"installed_on"`, `"teasers"`, `"dashboard"`, `"opened"`, `"surfaces"`} {
		if !strings.Contains(out, want) {
			t.Errorf("payload lacks %s:\n%s", want, out)
		}
	}
	if lc, ok := p["lifecycle"].(map[string]any); !ok || len(lc["installed_on"].(string)) != len("2006-01-02") {
		t.Errorf("lifecycle dates are by day: %v", p["lifecycle"])
	}
	dir := t.TempDir()
	out, err = cli(t, "signals", "export", "--out", dir, "--data-dir", e.data, "--config", e.cfg, "--rules", e.rules)
	if err != nil || !strings.Contains(out, "wrote ") {
		t.Fatalf("signals export: %v\n%s", err, out)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "signals-*.json"))
	if len(files) != 1 {
		t.Fatalf("outbox: %v", files)
	}
	b, _ := os.ReadFile(files[0])
	var exported map[string]any
	_ = json.Unmarshal(b, &exported)
	delete(exported, "identity")
	if eb, _ := json.Marshal(exported); strings.Contains(string(eb), "acme") {
		t.Error("the outbox file names the repository outside the identity section")
	}
	// After an export the next payload starts where it ended: page use was carried.
	out, _ = cli(t, "signals", "show", "--data-dir", e.data, "--config", e.cfg, "--rules", e.rules)
	if strings.Contains(out, `"page.findings"`) {
		t.Errorf("page use was sent already:\n%s", out)
	}
	// Off in the settings: show says so.
	os.WriteFile(e.cfg, []byte("version: 1\ncloud:\n  channels:\n    signals: false\n"), 0o600)
	out, _ = cli(t, "signals", "show", "--data-dir", e.data, "--config", e.cfg, "--rules", e.rules)
	if !strings.Contains(out, "Learning signals are off") {
		t.Errorf("off:\n%s", out)
	}
}
