// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package badge publishes a repository's PRI as a public badge.
//
// A badge is only ever published for a full scan of a clean checkout of a
// public GitHub repository, at a commit on its default branch, after the
// person proves they may (a GitHub sign-in with admin or maintain rights, or
// GitHub Actions' signed token for a badge already published). What is sent
// is the repository's name, the commit, the branch, versions, the scan time
// and the same nameless PRI facts the PRI channel sends: no code, no
// findings, no file names and nothing about the person.
package badge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/pri"
)

// Action is what a badge sign-in is for.
type Action string

// The badge actions.
const (
	Publish   Action = "publish"
	Unpublish Action = "unpublish"
)

// Build turns a repository's measurement into what a publish sends. The
// facts are keyed by a handle made with a fresh random salt, so it matches
// nothing the PRI channel ever sent. Only the code side is sent: a badge
// covers code.
func Build(m pri.Measurement, co Checkout, engineVersion, rulesVersion string, at time.Time) (cloudclient.BadgePayload, error) {
	t, err := Target(m)
	if err != nil {
		return cloudclient.BadgePayload{}, err
	}
	return cloudclient.BadgePayload{Repository: co.Repo, Commit: co.Commit, Branch: co.Branch, EngineVersion: engineVersion,
		RulesVersion: rulesVersion, ScannedAt: at.UTC().Format(time.RFC3339), Target: t}, nil
}

// Target is the nameless PRI facts of one measurement, code side only, under
// a handle made with a fresh random salt (what a badge sends as its target).
func Target(m pri.Measurement) (pri.TargetPayload, error) {
	m.Facts.Prod, m.Facts.Logs = nil, nil
	if m.Facts.Dev == nil {
		return pri.TargetPayload{}, errors.New("the scan has nothing to score")
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return pri.TargetPayload{}, err
	}
	ts := pri.BuildPayload(salt, []pri.Measurement{m})
	if len(ts) != 1 {
		return pri.TargetPayload{}, errors.New("the scan has nothing to score")
	}
	return ts[0], nil
}

// Preview is what "PRI if merged" sends: the repository's name and the
// targets of the pull request's base (nil when it could not be scored) and
// head. Nothing else: no commit, branch, finding or file.
func Preview(repo string, base *pri.TargetPayload, head pri.TargetPayload) cloudclient.BadgePreviewPayload {
	return cloudclient.BadgePreviewPayload{Repository: repo, Base: base, Head: head}
}

// Summary lists, in words, what a publish sends, followed by the exact
// request body: shown before the person agrees.
func Summary(p cloudclient.BadgePayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "  repository   %s\n  commit       %s\n  branch       %s\n", p.Repository, p.Commit, p.Branch)
	if p.EngineVersion != "" || p.RulesVersion != "" {
		fmt.Fprintf(&b, "  versions     engine %s, rules %s\n", orDash(p.EngineVersion), orDash(p.RulesVersion))
	}
	fmt.Fprintf(&b, "  scan time    %s\n", p.ScannedAt)
	if d := p.Target.Dev; d != nil {
		rules := 0
		for _, c := range d.Categories {
			rules += len(c.Rules)
		}
		fmt.Fprintf(&b, "  PRI facts    %d rule outcomes in %d categories, %d open findings (counted, not named), %d files checked\n",
			rules, len(d.Categories), len(d.RecFiles), d.FilesTotal)
	}
	b.WriteString("  Not sent: code, findings, file names, who you are, which computer.\n")
	if raw, err := json.MarshalIndent(p, "  ", "  "); err == nil {
		b.WriteString("Exactly this request body:\n  ")
		b.Write(raw)
		b.WriteString("\n")
	}
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ── The checkout ─────────────────────────────────────────────────────────────

var (
	// GitHub's own limits on owner and repository names.
	repoRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// ValidRepo says whether s is a GitHub owner/name.
func ValidRepo(s string) bool {
	if !repoRE.MatchString(s) {
		return false
	}
	_, name, _ := strings.Cut(s, "/")
	return name != "." && name != ".."
}

// GitHubRepo returns owner/name from a github.com remote address (https,
// ssh or scp-like), or false for anything else.
func GitHubRepo(remote string) (string, bool) {
	r := strings.TrimSpace(remote)
	var path string
	switch {
	case strings.HasPrefix(r, "git@github.com:"):
		path = strings.TrimPrefix(r, "git@github.com:")
	default:
		u, err := url.Parse(r)
		if err != nil || !strings.EqualFold(u.Hostname(), "github.com") {
			return "", false
		}
		switch u.Scheme {
		case "https", "ssh", "git":
		default:
			return "", false
		}
		if u.Port() != "" && u.Scheme == "https" {
			return "", false
		}
		path = strings.TrimPrefix(u.Path, "/")
	}
	path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	if !ValidRepo(path) {
		return "", false
	}
	return path, true
}

// Checkout is the git state a badge is published for.
type Checkout struct {
	Repo   string // owner/name on GitHub
	Commit string
	Branch string // the checked-out branch, "" when detached
}

// Git runs git in a folder; tests replace it.
var Git = func(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// Inspect checks that root is the top of a clean git checkout of a GitHub
// repository and returns what it is. repo, when given, overrides the origin
// remote (it must still be a GitHub owner/name).
func Inspect(root, repo string) (Checkout, error) {
	top, err := Git(root, "rev-parse", "--show-toplevel")
	if err != nil {
		return Checkout{}, fmt.Errorf("%s is not a git checkout: a badge is published for a commit", root)
	}
	if !samePath(top, root) {
		return Checkout{}, fmt.Errorf("scan the whole repository (%s), not a folder inside it: a badge covers the whole repository", top)
	}
	status, err := Git(root, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return Checkout{}, err
	}
	if status != "" {
		return Checkout{}, errors.New("the checkout has uncommitted or untracked changes: a badge is published only for a commit as it is on GitHub (commit, stash or remove them first)")
	}
	commit, err := Git(root, "rev-parse", "HEAD")
	if err != nil || !commitRE.MatchString(commit) {
		return Checkout{}, errors.New("the checkout has no commit yet")
	}
	if repo, err = ResolveRepo(root, repo); err != nil {
		return Checkout{}, err
	}
	branch, _ := Git(root, "symbolic-ref", "--quiet", "--short", "HEAD")
	return Checkout{Repo: repo, Commit: commit, Branch: branch}, nil
}

// ResolveRepo returns the GitHub owner/name: repo when given (checked), else
// the origin remote of the checkout at root.
func ResolveRepo(root, repo string) (string, error) {
	if repo != "" {
		if !ValidRepo(repo) {
			return "", fmt.Errorf("%q is not a GitHub owner/name", repo)
		}
		return repo, nil
	}
	remote, err := Git(root, "remote", "get-url", "origin")
	if err != nil {
		return "", errors.New("the checkout has no origin remote: give the repository with --repo owner/name")
	}
	name, ok := GitHubRepo(remote)
	if !ok {
		return "", errors.New("the origin remote is not on github.com: badges are for public GitHub repositories")
	}
	return name, nil
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	ra, _ = filepath.Abs(ra)
	rb, _ = filepath.Abs(rb)
	return ra == rb
}

// ── GitHub Actions ───────────────────────────────────────────────────────────

// ActionsRun is what GitHub Actions says about the run, from its environment.
type ActionsRun struct {
	Repo, Commit, Branch, Event string
	tokenURL, tokenReq          string
}

// FromActions reads GitHub Actions' environment. ok is false outside Actions.
// CanSign says whether the workflow may ask for a signed token
// (permissions: id-token: write; by default GitHub does not give it to pull
// requests from forks).
func FromActions(getenv func(string) string) (run ActionsRun, ok bool) {
	if getenv("GITHUB_ACTIONS") != "true" {
		return ActionsRun{}, false
	}
	run = ActionsRun{Repo: getenv("GITHUB_REPOSITORY"), Commit: getenv("GITHUB_SHA"), Event: getenv("GITHUB_EVENT_NAME"),
		tokenURL: getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), tokenReq: getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")}
	if getenv("GITHUB_REF_TYPE") == "branch" {
		run.Branch = getenv("GITHUB_REF_NAME")
	}
	return run, true
}

// CanSign reports whether a signed token can be asked for.
func (r ActionsRun) CanSign() bool { return r.tokenURL != "" && r.tokenReq != "" }

// Token asks GitHub for a signed token naming this run, for audience.
func (r ActionsRun) Token(ctx context.Context, hc *http.Client, audience string) (string, error) {
	if !r.CanSign() {
		return "", errors.New("this workflow cannot ask GitHub for a signed token: add `permissions: id-token: write` to the job")
	}
	u, err := url.Parse(r.tokenURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("audience", audience)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+r.tokenReq)
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("asking GitHub for a signed token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub refused a signed token (HTTP %d)", resp.StatusCode)
	}
	var v struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&v); err != nil || v.Value == "" {
		return "", errors.New("GitHub's signed token was not understood")
	}
	return v.Value, nil
}

// ── Browser sign-in ──────────────────────────────────────────────────────────

// Exchanger trades the browser's one-time code for a pass.
type Exchanger interface {
	BadgeStartURL(action, repo, commit, state, challenge, returnURL string) string
	BadgeExchange(ctx context.Context, code, verifier string) (cloudclient.BadgePass, error)
}

// SignIn opens the browser on a GitHub sign-in for action on repo and waits
// for it to come back to a listener on this computer (127.0.0.1 only). The
// PKCE verifier never leaves this process.
func SignIn(ctx context.Context, c Exchanger, action Action, repo, commit string, open func(string), out io.Writer) (cloudclient.BadgePass, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return cloudclient.BadgePass{}, err
	}
	defer ln.Close()
	verifier := randToken(32)
	state := randToken(16)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	ret := fmt.Sprintf("http://127.0.0.1:%d/badge/callback", ln.Addr().(*net.TCPAddr).Port)

	type reply struct{ code, err string }
	got := make(chan reply, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/badge/callback" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("state") != state {
			http.Error(w, "This sign-in was not started here.", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if e := q.Get("error"); e != "" {
			fmt.Fprintf(w, "Not signed in: %s. You can close this window and go back to the terminal.\n", Reason(e))
		} else {
			fmt.Fprintln(w, "Signed in. You can close this window and go back to the terminal.")
		}
		select {
		case got <- reply{code: q.Get("code"), err: q.Get("error")}:
		default:
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	start := c.BadgeStartURL(string(action), repo, commit, state, challenge, ret)
	fmt.Fprintf(out, "Sign in with GitHub to prove you maintain %s. Opening:\n  %s\n", repo, start)
	if open != nil {
		open(start)
	}
	select {
	case <-ctx.Done():
		return cloudclient.BadgePass{}, errors.New("the GitHub sign-in did not finish in time")
	case r := <-got:
		if r.err != "" {
			return cloudclient.BadgePass{}, errors.New(Reason(r.err))
		}
		if r.code == "" {
			return cloudclient.BadgePass{}, errors.New("the sign-in came back without a code")
		}
		return c.BadgeExchange(ctx, r.code, verifier)
	}
}

// Reason says in words why the cloud refused a sign-in or a publish.
func Reason(code string) string {
	switch code {
	case "access_denied":
		return "the GitHub sign-in was cancelled"
	case "not_found":
		return "GitHub does not show this repository to you"
	case "private_repo":
		return "the repository is private; badges are for public repositories"
	case "not_maintainer":
		return "you need admin or maintain rights on the repository"
	case "not_on_default_branch":
		return "the commit is not on the repository's default branch on GitHub (push it, or scan the default branch)"
	case "not_published":
		return "this repository has no published badge; publish it once from a laptop with --publish-badge, or from the official workflow (docs/badge.md)"
	case "not_public":
		return "the repository is not public"
	case "wrong_event":
		return "a badge is refreshed only from a push, schedule or workflow_dispatch run, never a pull request"
	case "wrong_branch":
		return "a badge is refreshed only from the default branch"
	}
	return code
}

func randToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
