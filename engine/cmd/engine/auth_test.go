package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
)

// fakeBrowser plays the person at the browser: it opens the page, presses
// the one button on it, and follows GitHub's redirects.
func fakeBrowser(t *testing.T) func(string) {
	return func(u string) {
		go func() {
			resp, err := http.Get(u)
			if err != nil {
				t.Errorf("browser: %v", err)
				return
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			page := string(b)
			if i := strings.Index(page, `action="`); i >= 0 {
				action := page[i+8:]
				action = action[:strings.Index(action, `"`)]
				j := strings.Index(page, `name="manifest" value="`)
				m := page[j+23:]
				m = m[:strings.Index(m, `"`)]
				un := strings.NewReplacer("&#34;", `"`, "&amp;", "&", "&#43;", "+", "&lt;", "<", "&gt;", ">", "&#39;", "'").Replace
				resp, err = http.PostForm(un(action), url.Values{"manifest": {un(m)}})
				if err != nil {
					t.Errorf("browser post: %v", err)
					return
				}
				rb, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				t.Logf("browser ended at %s %s %.200s", resp.Request.URL, resp.Status, rb)
			} else {
				t.Logf("browser page without a form: %.300s", page)
			}
		}()
	}
}

func TestConnectLoginStatusFromTheCLI(t *testing.T) {
	gh := ghtest.New()
	defer gh.Close()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	os.WriteFile(cfg, []byte("version: 1\nintegrations:\n  github:\n    api: "+gh.URL+"/api/v3\n    web: "+gh.URL+"\n"), 0o600)
	old := browserOpener
	browserOpener = fakeBrowser(t)
	defer func() { browserOpener = old }()
	common := []string{"--data-dir", filepath.Join(dir, "data"), "--config", cfg}

	var out, errw bytes.Buffer
	if err := run(append([]string{"connect", "github", "--port", "0", "--console", "http://127.0.0.1:7600", "--timeout", "20s"}, common...), &out, &errw); err != nil {
		t.Fatalf("connect: %v\n%s%s", err, out.String(), errw.String())
	}
	if !strings.Contains(out.String(), "Connected: app tomosu-test owned by acme") {
		t.Fatalf("connect output: %s", out.String())
	}
	a := ghapp.OpenStore(filepath.Join(dir, "data")).App()
	if a == nil || a.Base != "http://127.0.0.1:7600" {
		t.Fatalf("the app calls back to the console, not the CLI's temporary port: %+v", a)
	}

	out.Reset()
	if err := run(append([]string{"login", "github", "--timeout", "20s"}, common...), &out, &errw); err != nil {
		t.Fatalf("login: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Signed in to GitHub as octo") {
		t.Fatalf("login output: %s", out.String())
	}

	gh.DeviceFlow = true
	out.Reset()
	if err := run(append([]string{"login", "github", "--device", "--timeout", "20s"}, common...), &out, &errw); err != nil || !strings.Contains(out.String(), "ABCD-1234") {
		t.Fatalf("device login: %v %s", err, out.String())
	}

	out.Reset()
	if err := run(append([]string{"auth", "status", "--json"}, common...), &out, &errw); err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if st["user"] != "octo" || st["app"] != "tomosu-test" {
		t.Fatalf("status: %v", st)
	}
	if repos, _ := st["writable_repos"].([]any); len(repos) != 1 || repos[0] != "acme/shop" {
		t.Fatalf("writable repos: %v", st["writable_repos"])
	}

	out.Reset()
	if err := run(append([]string{"logout"}, common...), &out, &errw); err != nil {
		t.Fatal(err)
	}
	if err := run(append([]string{"disconnect", "github"}, common...), &out, &errw); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	run(append([]string{"auth", "status"}, common...), &out, &errw)
	if !strings.Contains(out.String(), "not connected") {
		t.Fatalf("after disconnect: %s", out.String())
	}
}
