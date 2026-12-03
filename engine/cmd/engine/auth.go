// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// GitHub from the terminal: `connect github` creates the customer's own
// GitHub App (the same manifest flow as the console's Connect GitHub), and
// `login github`, `logout`, `auth status` and `disconnect github` manage the
// sign-in the CLI uses for actions taken on the user's behalf.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	iofs "io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/signals"
)

// githubHosts returns github.com or the Enterprise Server from the config.
func githubHosts(cfg *config.Config) ghapp.Hosts {
	if cfg == nil {
		return ghapp.DefaultHosts
	}
	return ghapp.HostsFor(cfg.Integrations.GitHub.API, cfg.Integrations.GitHub.Web)
}

// openBrowser tries to open url; failing is fine, the URL is printed too.
func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

var browserOpener = openBrowser

func authCommandFlags(name string) (*flag.FlagSet, engineFlags, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	return fs, ef, cf
}

func loadAuthConfig(fs *flag.FlagSet, cf string, errw io.Writer) (*config.Config, error) {
	if _, err := agentConfig(fs, cf, errw); err != nil {
		return nil, err
	}
	return loadConfig(cf, false, io.Discard)
}

var continueTmpl = template.Must(template.New("c").Parse(`<!doctype html><html><head><meta charset="utf-8"><title>Create the app on GitHub</title></head>
<body style="font:16px system-ui;max-width:640px;margin:40px auto">
<h1>Create the app on GitHub</h1><p>This creates a private GitHub App {{if .Org}}in <b>{{.Org}}</b>{{else}}in your personal account{{end}}. Its keys come back to your engine only. It asks for:</p>
<ul>{{range $k, $v := .Perms}}<li>{{$k}}: {{$v}}</li>{{end}}</ul>
<form method="post" action="{{.Action}}"><input type="hidden" name="manifest" value="{{.Manifest}}"><button type="submit" style="font-size:16px;padding:8px 16px">Create the app on GitHub</button></form></body></html>`))

// connect github: serve a page on a local port that posts the app
// description to GitHub, receive the result, keep the keys.
func runConnect(args []string, out, errw io.Writer) error {
	if len(args) > 0 && (args[0] == "gitlab" || args[0] == "bitbucket") {
		return connectForge(args[0], args[1:], out, errw)
	}
	if len(args) == 0 || args[0] != "github" {
		return usageError{"usage: connect github [--org ORG] [--name NAME] [--console URL] | connect gitlab|bitbucket --client-id ID [--secret-file F] [--url URL] [--engine URL]"}
	}
	fs, ef, cf := authCommandFlags("connect github")
	org := fs.String("org", "", "GitHub organisation that owns the repositories; the app can only be installed where it is created (default: your personal account)")
	name := fs.String("name", "", "app name, unique on GitHub (default: \""+brand.DisplayName+" for ORG\", or a random suffix without --org)")
	console := fs.String("console", "http://127.0.0.1:7600", "address people open the engine's console at (sign-in comes back there)")
	port := fs.String("port", ghapp.CLIPort, "local port for this command")
	wait := fs.Duration("timeout", 15*time.Minute, "how long to wait for GitHub")
	if _, err := parseAnywhere(fs, args[1:]); err != nil {
		return err
	}
	cfg, err := loadAuthConfig(fs, *cf, errw)
	if err != nil {
		return err
	}
	st := ghapp.OpenStore(ef.dir())
	if a := st.App(); a != nil {
		fmt.Fprintf(out, "GitHub is already connected: app %s owned by %s (%s). Run `%s disconnect github` first to replace it.\n", a.Slug, a.Owner, a.SettingsURL(), brand.BinaryName)
		return nil
	}
	h := githubHosts(cfg)
	ln, err := net.Listen("tcp", "127.0.0.1:"+*port)
	if err != nil {
		return fmt.Errorf("local port %s: %w (use --port)", *port, err)
	}
	local := "http://" + ln.Addr().String()
	state := ghapp.NewState()
	*org = ghapp.NormalizeOrg(*org)
	if strings.ContainsAny(*org, " \t") {
		return usageError{fmt.Sprintf("GitHub organisation names have no spaces; use the name from its address, github.com/NAME (for example %q)", strings.Join(strings.Fields(*org), "-"))}
	}
	m := ghapp.NewManifest(ghapp.AppName(*name, *org, brand.DisplayName), strings.TrimRight(*console, "/"), *console)
	m.RedirectURL = local + "/connect/github/created"
	done := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = continueTmpl.Execute(w, map[string]any{"Action": h.NewURL(*org, state), "Manifest": mustJSON(m), "Org": *org, "Perms": ghapp.Permissions})
	})
	mux.HandleFunc("/connect/github/created", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != state {
			http.Error(w, "unknown state", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		a, err := ghapp.NewClient(h).Convert(ctx, r.URL.Query().Get("code"), *console)
		if err == nil {
			err = st.SaveApp(a)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			done <- err
			return
		}
		http.Redirect(w, r, a.InstallURL(), http.StatusSeeOther)
		done <- nil
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer shutdownGracefully(srv)
	fmt.Fprintf(out, "Open %s in a browser on this machine to create the app (opening it now).\n", local)
	browserOpener(local)
	select {
	case err := <-done:
		if err != nil {
			return codeError{code: exitScanError, msg: "connecting GitHub: " + err.Error()}
		}
	case <-time.After(*wait):
		return codeError{code: exitScanError, msg: "timed out waiting for GitHub; run the command again"}
	}
	a := st.App()
	fmt.Fprintf(out, "Connected: app %s owned by %s. Its keys are in %s (readable by you only).\nNext: choose its repositories at %s, then run `%s login github`.\n",
		a.Slug, a.Owner, st.Dir(), a.InstallURL(), brand.BinaryName)
	if a.PersonalOwner() {
		fmt.Fprintf(out, "Note: the app belongs to your personal account %s, so it can scan %s's own repositories, private ones included; GitHub does not offer an organisation's repositories to an app created outside it. For an organisation's repositories, run `%s disconnect github`, then `%s connect github --org ORG`, and delete the old app at %s.\n", a.Owner, a.Owner, brand.BinaryName, brand.BinaryName, a.SettingsURL())
	}
	logEvents(ef.dir(), cfg, events.Event{Kind: events.KindAccess, Source: "cli", Actor: a.Owner, Detail: "connected app " + a.Slug})
	return nil
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func runDisconnect(args []string, out, errw io.Writer) error {
	if len(args) > 0 && (args[0] == "gitlab" || args[0] == "bitbucket") {
		return disconnectForge(args[0], args[1:], out)
	}
	if len(args) == 0 || args[0] != "github" {
		return usageError{"usage: disconnect github|gitlab|bitbucket"}
	}
	fs, ef, cf := authCommandFlags("disconnect github")
	if _, err := parseAnywhere(fs, args[1:]); err != nil {
		return err
	}
	cfg, err := loadAuthConfig(fs, *cf, errw)
	if err != nil {
		return err
	}
	st := ghapp.OpenStore(ef.dir())
	a := st.App()
	if a == nil {
		fmt.Fprintln(out, "GitHub is not connected.")
		return nil
	}
	if err := st.Disconnect(); err != nil {
		return err
	}
	fmt.Fprintf(out, "Disconnected. The app still exists on GitHub; delete it at %s\n", a.SettingsURL())
	logEvents(ef.dir(), cfg, events.Event{Kind: events.KindAccess, Source: "cli", Detail: "disconnected app " + a.Slug})
	return nil
}

func runLogin(args []string, out, errw io.Writer) error {
	if len(args) > 0 && (args[0] == "gitlab" || args[0] == "bitbucket" || (args[0] == "github" && wantsEngine(args[1:]))) {
		return engineLogin(args[0], args[1:], out, errw)
	}
	if len(args) == 0 || args[0] != "github" {
		return usageError{"usage: login github [--device] | login github|gitlab|bitbucket --engine URL [--no-browser]"}
	}
	fs, ef, cf := authCommandFlags("login github")
	device := fs.Bool("device", false, "sign in with a code on another device (for a terminal without a browser)")
	wait := fs.Duration("timeout", 10*time.Minute, "how long to wait")
	if _, err := parseAnywhere(fs, args[1:]); err != nil {
		return err
	}
	cfg, err := loadAuthConfig(fs, *cf, errw)
	if err != nil {
		return err
	}
	st := ghapp.OpenStore(ef.dir())
	a := st.App()
	if a == nil {
		return codeError{code: exitScanError, msg: fmt.Sprintf("GitHub is not connected: run `%s connect github` (or use Connect GitHub in the console)", brand.BinaryName)}
	}
	cl := ghapp.NewClient(a.Hosts())
	ctx, cancel := context.WithTimeout(context.Background(), *wait)
	defer cancel()
	var tok *ghapp.Token
	if *device {
		var d *ghapp.DeviceCode
		if d, err = cl.StartDevice(ctx, a); err != nil {
			return codeError{code: exitScanError, msg: err.Error()}
		}
		fmt.Fprintf(out, "Open %s and enter the code %s\n", d.VerificationURI, d.UserCode)
		tok, err = cl.PollDevice(ctx, a, d)
	} else {
		tok, err = browserLogin(ctx, cl, a, out)
	}
	if err != nil {
		return codeError{code: exitScanError, msg: "sign-in: " + err.Error()}
	}
	user, err := cl.Me(ctx, tok.Access)
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	if err := st.SaveLogin(&ghapp.Login{User: *user, Token: *tok}); err != nil {
		return err
	}
	fmt.Fprintf(out, "Signed in to GitHub as %s.\n", user.Login)
	logEvents(ef.dir(), cfg, events.Event{Kind: events.KindAccess, Source: "cli", Actor: user.Login, Detail: "signed in with GitHub"})
	// Kept for the identity part only while it may be sent.
	if identityAllowed(effectiveConfig(cfg), ef.dir()) {
		signals.OpenStore(ef.dir()).SignedIn(signals.Person{Login: user.Login, GitHubID: user.ID, Name: user.Name, Host: "github"})
	}
	return nil
}

// shutdownGracefully stops a one-shot local server after the response being
// written has been delivered. These servers answer once and the command that
// started them exits right after the handler hands over its result; closing
// at that moment can drop the connection before the browser has the page, so
// the person sees a connection error instead of "Signed in".
func shutdownGracefully(srv *http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if srv.Shutdown(ctx) != nil {
		_ = srv.Close()
	}
}

// browserLogin receives the sign-in on the fixed local port registered as
// one of the app's callback addresses.
func browserLogin(ctx context.Context, cl *ghapp.Client, a *ghapp.App, out io.Writer) (*ghapp.Token, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:"+ghapp.CLIPort)
	if err != nil {
		return nil, fmt.Errorf("local port %s is busy (%v); use --device", ghapp.CLIPort, err)
	}
	redirect := "http://127.0.0.1:" + ghapp.CLIPort + "/auth/github/callback"
	state := ghapp.NewState()
	type result struct {
		tok *ghapp.Token
		err error
	}
	got := make(chan result, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/github/callback" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("state") != state {
			http.Error(w, "unknown state", http.StatusBadRequest)
			return
		}
		tok, err := cl.Exchange(r.Context(), a, r.URL.Query().Get("code"), redirect)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
		} else {
			fmt.Fprintln(w, "Signed in. You can close this tab.")
		}
		got <- result{tok, err}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer shutdownGracefully(srv)
	u := a.AuthorizeURL(redirect, state)
	fmt.Fprintf(out, "Opening GitHub to sign in. If no browser opens, visit:\n%s\n", u)
	browserOpener(u)
	select {
	case r := <-got:
		return r.tok, r.err
	case <-ctx.Done():
		return nil, errors.New("timed out waiting for the sign-in; try --device")
	}
}

func runLogout(args []string, out, errw io.Writer) error {
	if len(args) > 0 && (args[0] == "github" || args[0] == "gitlab" || args[0] == "bitbucket") {
		if args[0] != "github" || wantsEngine(args[1:]) {
			return engineLogout(args[1:], out)
		}
		args = args[1:]
	} else if wantsEngine(args) {
		return engineLogout(args, out)
	}
	fs, ef, _ := authCommandFlags("logout")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if err := ghapp.OpenStore(ef.dir()).Logout(); err != nil {
		return err
	}
	fmt.Fprintln(out, "Signed out of GitHub on this machine.")
	return nil
}

func runAuth(args []string, out, errw io.Writer) error {
	if len(args) == 0 || args[0] != "status" {
		return usageError{"usage: auth status [--json]"}
	}
	fs, ef, _ := authCommandFlags("auth status")
	asJSON := fs.Bool("json", false, "print as JSON")
	if _, err := parseAnywhere(fs, args[1:]); err != nil {
		return err
	}
	st := ghapp.OpenStore(ef.dir())
	a, l := st.App(), st.Login()
	res := map[string]any{"github_connected": a != nil, "signed_in": l != nil}
	if a != nil {
		res["app"], res["owner"], res["settings"], res["console"] = a.Slug, a.Owner, a.SettingsURL(), a.Base
	}
	if l != nil {
		res["user"] = l.User.Login
		if !l.Token.Expires.IsZero() {
			res["token_expires"] = l.Token.Expires
		}
	}
	if a != nil && l != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if tok, _, err := st.UserToken(ctx); err == nil {
			if repos, err := ghapp.NewClient(a.Hosts()).Repos(ctx, tok); err == nil {
				var names []string
				for _, r := range repos {
					if r.Push {
						names = append(names, r.FullName)
					}
				}
				res["writable_repos"] = names
			}
		} else {
			res["problem"] = err.Error()
		}
	}
	engines := engineSessionsStatus()
	if len(engines) > 0 {
		res["engines"] = engines
	}
	if *asJSON {
		return writeJSONOut(out, res)
	}
	defer func() {
		for _, e := range engines {
			fmt.Fprintf(out, "Engine %s: signed in with %s as %v", e["engine"], forgeTitle(fmt.Sprint(e["host"])), e["user"])
			if p, ok := e["problem"]; ok {
				fmt.Fprintf(out, " (problem: %v)", p)
			} else if e["admin"] == true {
				fmt.Fprint(out, ", admin")
			}
			fmt.Fprintln(out)
		}
	}()
	switch {
	case a == nil:
		fmt.Fprintf(out, "GitHub: not connected. Changes in the console use the start-up key. Connect with `%s connect github`.\n", brand.BinaryName)
	default:
		fmt.Fprintf(out, "GitHub: connected, app %s owned by %s (%s)\n", a.Slug, a.Owner, a.SettingsURL())
		if a.PersonalOwner() {
			fmt.Fprintf(out, "Note: the app belongs to your personal account %s, so GitHub only lets it be installed on %s's own repositories. For an organisation's repositories, run `%s disconnect github`, then `%s connect github --org ORG`, and delete the old app at %s.\n", a.Owner, a.Owner, brand.BinaryName, brand.BinaryName, a.SettingsURL())
		}
		if l == nil {
			fmt.Fprintf(out, "This machine: not signed in (`%s login github`)\n", brand.BinaryName)
		} else {
			fmt.Fprintf(out, "This machine: signed in as %s\n", l.User.Login)
			if p, ok := res["problem"]; ok {
				fmt.Fprintf(out, "Problem: %v\n", p)
			}
			if names, ok := res["writable_repos"].([]string); ok {
				fmt.Fprintf(out, "Repositories you can open pull requests on: %s\n", strings.Join(names, ", "))
			}
		}
	}
	return nil
}

// dev fake-github: a stand-in GitHub on this machine, to try Connect GitHub
// and sign-in without a GitHub organisation. It approves every sign-in as
// the user "octo", with write access to the repositories named.
func devFakeGitHub(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("dev fake-github", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:7701", "address to listen on")
	public := fs.String("url", "", "address browsers reach it at (default: the listen address)")
	repos := fs.String("repos", "acme/shop", "comma-separated repositories octo can push to")
	readOnly := fs.String("read-only", "", "comma-separated repositories octo can only read")
	var files []string
	fs.Func("files", "repo=folder: put a folder's files on a repository's default branch (repeatable)", func(v string) error { files = append(files, v); return nil })
	if err := fs.Parse(args); err != nil {
		return err
	}
	f, err := ghtest.NewAt(*listen)
	if err != nil {
		return err
	}
	defer f.Close()
	f.PublicURL = strings.TrimRight(*public, "/")
	base := firstNonEmpty(f.PublicURL, f.URL)
	f.DeviceFlow = true
	f.Repos = nil
	for _, r := range strings.Split(*repos, ",") {
		if r = strings.TrimSpace(r); r != "" {
			f.Repos = append(f.Repos, ghtest.Repo{FullName: r, Push: true})
		}
	}
	for _, r := range strings.Split(*readOnly, ",") {
		if r = strings.TrimSpace(r); r != "" {
			f.Repos = append(f.Repos, ghtest.Repo{FullName: r})
		}
	}
	for _, spec := range files {
		repo, dir, ok := strings.Cut(spec, "=")
		if !ok {
			return fmt.Errorf("--files wants repo=folder, got %q", spec)
		}
		err := filepath.WalkDir(dir, func(p string, d iofs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			f.AddFile(repo, filepath.ToSlash(rel), string(b))
			return nil
		})
		if err != nil {
			return err
		}
		// A second branch, so Scan a branch has something to choose.
		f.AddBranch(repo, "feature/new-checkout")
	}
	fmt.Fprintf(out, "fake GitHub (not the real one) on %s\nPoint the engine at it with:\n  %s=%s/api/v3\n  %s=%s\nEveryone who signs in here is \"octo\".\n",
		base, brand.Env("INTEGRATIONS_GITHUB_API"), base, brand.Env("INTEGRATIONS_GITHUB_WEB"), base)
	select {}
}
