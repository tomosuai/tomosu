// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Signing this terminal in to a running engine, and connecting GitLab and
// Bitbucket to it: the terminal side of the console's Connect page and its
// "Sign in with GitHub / GitLab / Bitbucket" buttons (engine/ui clilogin.go).

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/internal/safehttp"
)

func forgeTitle(host string) string {
	switch host {
	case "gitlab":
		return "GitLab"
	case "bitbucket":
		return "Bitbucket"
	}
	return "GitHub"
}

// wantsEngine says whether a command was pointed at a running engine.
func wantsEngine(args []string) bool {
	for _, a := range args {
		if a == "--engine" || a == "-engine" || strings.HasPrefix(a, "--engine=") || strings.HasPrefix(a, "-engine=") {
			return true
		}
	}
	return false
}

// engineLogin signs this terminal in to an engine with host, like a device
// sign-in: it shows a code, the person confirms it in a browser and signs
// in with the host, and the engine hands this terminal a session of its own.
func engineLogin(host string, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("login "+host, flag.ContinueOnError)
	engine := fs.String("engine", defaultEngine(), "running engine (env "+brand.Env("ENGINE")+")")
	noBrowser := fs.Bool("no-browser", false, "only print the address to open (for a terminal on another computer)")
	wait := fs.Duration("timeout", 10*time.Minute, "how long to wait for the sign-in")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	// No key and no session: these two calls are how a terminal gets one.
	anon := &engineClient{base: strings.TrimRight(*engine, "/"), http: safehttp.Guard(&http.Client{Timeout: 15 * time.Second})}
	var start struct {
		Device   string `json:"device_code"`
		User     string `json:"user_code"`
		Verify   string `json:"verify_url"`
		Interval int    `json:"interval"`
	}
	if err := anon.post("/api/cli/login/start", url.Values{"host": {host}}, &start); err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	fmt.Fprintf(out, "To sign this terminal in to %s with %s, open:\n  %s\nand check that it shows the code %s\n", anon.base, forgeTitle(host), start.Verify, start.User)
	if !*noBrowser {
		browserOpener(start.Verify)
	}
	every := time.Duration(max(start.Interval, 1)) * time.Second
	deadline := time.Now().Add(*wait)
	for time.Now().Before(deadline) {
		time.Sleep(every)
		var poll struct {
			Status  string `json:"status"`
			Session string `json:"session"`
			CSRF    string `json:"csrf"`
			Host    string `json:"host"`
			Login   string `json:"login"`
			Expires string `json:"expires"`
		}
		if err := anon.post("/api/cli/login/poll", url.Values{"device_code": {start.Device}}, &poll); err != nil {
			return codeError{code: exitScanError, msg: "sign-in: " + err.Error()}
		}
		if poll.Status != "done" {
			continue
		}
		exp, _ := time.Parse(time.RFC3339, poll.Expires)
		if err := putEngineSession(anon.base, engineSession{Session: poll.Session, CSRF: poll.CSRF, Host: poll.Host, Login: poll.Login, Expires: exp}); err != nil {
			return err
		}
		fmt.Fprintf(out, "Signed in to %s with %s as %s. Commands with --engine %s now act as you.\n", anon.base, forgeTitle(poll.Host), poll.Login, anon.base)
		return nil
	}
	return codeError{code: exitScanError, msg: "timed out waiting for the sign-in; run the command again"}
}

// engineLogout signs this terminal out of an engine.
func engineLogout(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("logout", flag.ContinueOnError)
	engine := fs.String("engine", defaultEngine(), "running engine (env "+brand.Env("ENGINE")+")")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	c := newEngineClient(*engine, "")
	if c.signedIn() {
		_ = c.post("/auth/logout", url.Values{}, nil) // the engine forgets it too; best effort
	}
	se, err := dropEngineSession(*engine)
	if err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	fmt.Fprintf(out, "Signed out of %s (%s as %s).\n", engineKey(*engine), forgeTitle(se.Host), se.Login)
	return nil
}

// engineSessionsStatus is the engines this terminal is signed in to, each
// checked with the engine itself.
func engineSessionsStatus() []map[string]any {
	var out []map[string]any
	for _, e := range engineSessionList() {
		row := map[string]any{"engine": e.Engine, "host": e.Host, "user": e.Login, "expires": e.Expires}
		var me struct {
			SignedIn bool   `json:"signed_in"`
			User     string `json:"user"`
			Admin    bool   `json:"admin"`
		}
		if err := newEngineClient(e.Engine, "").get("/api/auth/me", &me); err != nil {
			row["problem"] = err.Error()
		} else if !me.SignedIn {
			row["problem"] = "the engine no longer knows this sign-in; run login again"
		} else {
			row["admin"] = me.Admin
		}
		out = append(out, row)
	}
	return out
}

// connectForge registers the customer's own GitLab or Bitbucket OAuth
// application with a running engine (the console's Connect GitLab /
// Connect Bitbucket form). The secret is read from a file or standard input,
// never from a flag, so it stays out of shell history.
func connectForge(host string, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("connect "+host, flag.ContinueOnError)
	engine := fs.String("engine", defaultEngine(), "running engine (env "+brand.Env("ENGINE")+")")
	token := fs.String("token", "", "an access key or the start-up key (default: this terminal's sign-in, then "+brand.Env("UI_TOKEN")+")")
	id := fs.String("client-id", "", "the OAuth application's "+map[bool]string{true: "Application ID", false: "Key"}[host == "gitlab"])
	secretFile := fs.String("secret-file", "", "file holding the application's secret (\"-\" or unset: read it from standard input)")
	web := fs.String("url", "", "your own server, for self-managed GitLab (default: "+map[bool]string{true: "https://gitlab.com", false: "https://bitbucket.org"}[host == "gitlab"]+")")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if strings.TrimSpace(*id) == "" {
		return usageError{"usage: connect " + host + " --client-id ID [--secret-file FILE] [--url URL]   (the secret is read from standard input when no file is given)"}
	}
	secret, err := readSecret(*secretFile, os.Stdin, errw, forgeTitle(host)+" application secret")
	if err != nil {
		return err
	}
	var resp map[string]any
	if err := newEngineClient(*engine, *token).post("/connect/"+host+"/save", url.Values{"client_id": {*id}, "secret": {secret}, "web": {*web}}, &resp); err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	fmt.Fprintf(out, "%s connected to %s. People sign in with `%s login %s --engine %s` or in the console.\n", forgeTitle(host), strings.TrimRight(*engine, "/"), brand.BinaryName, host, strings.TrimRight(*engine, "/"))
	return nil
}

func disconnectForge(host string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("disconnect "+host, flag.ContinueOnError)
	engine := fs.String("engine", defaultEngine(), "running engine (env "+brand.Env("ENGINE")+")")
	token := fs.String("token", "", "an access key or the start-up key")
	if _, err := parseAnywhere(fs, args); err != nil {
		return err
	}
	var resp map[string]any
	if err := newEngineClient(*engine, *token).post("/connect/"+host+"/disconnect", url.Values{}, &resp); err != nil {
		return codeError{code: exitScanError, msg: err.Error()}
	}
	fmt.Fprintf(out, "%s disconnected; everyone signed in with it is signed out.\n", forgeTitle(host))
	return nil
}

// readSecret reads a secret from a file, or from in (prompting on errw when
// in is a terminal).
func readSecret(file string, in *os.File, errw io.Writer, what string) (string, error) {
	if file != "" && file != "-" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	if fi, err := in.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprintf(errw, "%s: ", what)
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	s := strings.TrimSpace(line)
	if s == "" {
		return "", usageError{"no " + what + " given (pass --secret-file or pipe it in)"}
	}
	return s, nil
}
