// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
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

func TestFixAcceptOpensAPullRequestFromTheCLI(t *testing.T) {
	gh := ghtest.New()
	defer gh.Close()
	gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true, Private: true}}
	src, _ := os.ReadFile("../../../demo/shop/app.py")
	gh.AddFile("demo/shop", "app.py", string(src))
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	st := ghapp.OpenStore(data)
	cl := ghapp.NewClient(gh.Hosts())
	a, _ := cl.Convert(context.Background(), "manifest-code", "http://127.0.0.1:7600")
	st.SaveApp(a)
	tok, _ := cl.Exchange(context.Background(), a, gh.Code(), "x")
	st.SaveLogin(&ghapp.Login{User: ghapp.User{Login: "octo"}, Token: *tok})

	var errw bytes.Buffer
	ls, err := scanLocal("../../../demo/shop", "demo/shop", "../../../rules", engineFlags{dataDir: &data, trust: new(string), licenseID: new(string)}, &errw, true)
	if err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, f := range ls.findings {
		if f.CheckID == "01.retry-backoff" && f.Location.Symbol == "checkout" {
			id = f.ID
		}
	}
	var out bytes.Buffer
	if err := run([]string{"fix", "accept", "--pr", "--repo", "demo/shop", "--rules", "../../../rules", "--data-dir", data, id, "../../../demo/shop"}, &out, &errw); err != nil {
		t.Fatalf("%v\n%s%s", err, out.String(), errw.String())
	}
	if !strings.Contains(out.String(), "pull request opened: "+gh.URL+"/demo/shop/pull/1") {
		t.Fatalf("out: %s", out.String())
	}
	if c, _ := os.ReadFile("../../../demo/shop/app.py"); string(c) != string(src) {
		t.Fatal("--pr must not change the checkout")
	}
	out.Reset()
	if err := run([]string{"fix", "prs", "--data-dir", data}, &out, &errw); err != nil || !strings.Contains(out.String(), "1 opened") {
		t.Fatalf("fix prs: %v %s", err, out.String())
	}
}

func TestScanABranchFromTheCLI(t *testing.T) {
	gh := ghtest.New()
	defer gh.Close()
	gh.Repos = []ghtest.Repo{{FullName: "acme/shop", Push: true}}
	src, _ := os.ReadFile("../../../demo/shop/app.py")
	gh.AddFile("acme/shop", "app.py", "print('ok')\n")
	gh.AddBranch("acme/shop", "feature/pay")
	gh.AddFileOn("acme/shop", "feature/pay", "app.py", string(src))
	data := filepath.Join(t.TempDir(), "data")
	st := ghapp.OpenStore(data)
	cl := ghapp.NewClient(gh.Hosts())
	a, _ := cl.Convert(context.Background(), "manifest-code", "http://127.0.0.1:7600")
	st.SaveApp(a)
	tok, _ := cl.Exchange(context.Background(), a, gh.Code(), "x")
	st.SaveLogin(&ghapp.Login{User: ghapp.User{Login: "octo"}, Token: *tok})
	var out, errw bytes.Buffer
	err := run([]string{"scan", "--github", "acme/shop", "--branch", "feature/pay", "--rules", "../../../rules", "--data-dir", data, "--format", "json"}, &out, &errw)
	if err != nil {
		t.Fatalf("%v\n%s", err, errw.String())
	}
	if !strings.Contains(out.String(), `"repo": "acme/shop"`) || !strings.Contains(out.String(), "01.retry-backoff") || !strings.Contains(errw.String(), "deleted afterwards") {
		t.Fatalf("out: %.500s\nerr: %s", out.String(), errw.String())
	}
	out.Reset()
	if err := run([]string{"scan", "--github", "acme/shop", "--rules", "../../../rules", "--data-dir", data}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "01.retry-backoff") {
		t.Fatal("the default branch (main) has no such problem")
	}
}

// The one-shot servers hand their result to the command, which then exits. The page being
// sent must still reach the browser: closing the server at that moment used to cut it off,
// now and then (a connection error in the tab instead of "Signed in").
func TestAOneShotServerDeliversItsPageBeforeItStops(t *testing.T) {
	for i := 0; i < 30; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{}, 1)
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintln(w, "Signed in. You can close this tab.")
			done <- struct{}{} // the command carries on, as it does after the handler's result is read
		})}
		go func() { _ = srv.Serve(ln) }()

		type reply struct {
			body string
			err  error
		}
		got := make(chan reply, 1)
		go func() {
			resp, err := http.Get("http://" + ln.Addr().String() + "/")
			if err != nil {
				got <- reply{err: err}
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			got <- reply{body: string(b)}
		}()
		<-done
		shutdownGracefully(srv) // exactly what the command does the moment it has the result
		r := <-got
		if r.err != nil || !strings.Contains(r.body, "Signed in") {
			t.Fatalf("round %d: the page did not reach the browser: %v %q", i, r.err, r.body)
		}
	}
}
