// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/tomosuai/tomosu/engine/appsvc"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// appWebhookSecretEnv holds the webhook secret itself, for platforms that
// pass secrets as variables (a flag would show it in the process list).
var appWebhookSecretEnv = brand.Env("APP_SERVE_WEBHOOK_SECRET")

func runApp(args []string, out, errw io.Writer) error {
	if len(args) == 0 || (args[0] != "serve" && args[0] != "run") {
		u := fmt.Sprintf("usage: %[1]s app serve [flags]   (see docs/github-app-service.md)\n       %[1]s app run [flags] [path]   (in GitHub Actions; see docs/github-app.md)", brand.BinaryName)
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			return usageError{fmt.Sprintf("unknown app command %q\n%s", args[0], u)}
		}
		return usageError{u}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args[0] == "run" {
		return appRun(ctx, args[1:], out, errw)
	}
	return appServe(ctx, args[1:], out, errw)
}

// appServe runs the GitHub App service until ctx ends.
func appServe(ctx context.Context, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("app serve", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:7700", "address to listen on (0.0.0.0:7700 in a container behind a proxy)")
	appID := fs.String("app-id", "", "the GitHub App's id (or its client id)")
	keyFile := fs.String("private-key-file", "", "the GitHub App's private key (PEM file)")
	secretFile := fs.String("webhook-secret-file", "", "file holding the app's webhook secret (or set "+appWebhookSecretEnv+"); required")
	dataDir := fs.String("data-dir", "", "data directory; installations are kept in <data-dir>/app-service (default "+brand.ConfigDir+"/data)")
	api := fs.String("github-api", "https://api.github.com", "GitHub REST API address (https://HOST/api/v3 for GitHub Enterprise Server)")
	issuer := fs.String("oidc-issuer", appsvc.DefaultIssuer, "OIDC issuer of the workflows' tokens")
	audience := fs.String("oidc-audience", "", "audience workflows request their OIDC token for; required")
	trustProxy := fs.Bool("trust-proxy", false, "behind a reverse proxy: rate-limit by the last X-Forwarded-For address")
	setupLimit := fs.Int("setup-pr-limit", 20, "repositories per installation event that get a setup pull request; 0 turns setup pull requests off")
	workflowRef := fs.String("workflow-ref", appsvc.DefaultWorkflowRef, "tag of the reusable workflow the setup pull request's workflow calls")
	badgeBase := fs.String("badge-base-url", "", "where PRI badges are served (<url>/badge/OWNER/REPO.svg), for the badge line the setup pull request offers; empty leaves the line out")
	docsURL := fs.String("docs-url", "", "documentation linked from setup pull requests and command replies")
	eventsURL := fs.String("events-url", "", "where to send what the service did, as JSON events (https, or http to this machine); empty sends nothing")
	eventsTokenFile := fs.String("events-token-file", "", "file holding the bearer token sent with the events; required with --events-url")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageError{fmt.Sprintf("app serve takes no arguments, got %q", fs.Arg(0))}
	}
	if err := config.ApplyEnvFlags(fs); err != nil {
		return err
	}

	var secret []byte
	if *secretFile != "" {
		b, err := os.ReadFile(expandHome(*secretFile))
		if err != nil {
			return fmt.Errorf("webhook secret: %w", err)
		}
		secret = []byte(strings.TrimRight(string(b), "\r\n"))
	} else if v := os.Getenv(appWebhookSecretEnv); v != "" {
		secret = []byte(v)
	}
	if len(secret) == 0 {
		return errors.New("app serve needs the app's webhook secret: --webhook-secret-file FILE or " + appWebhookSecretEnv + " (it refuses unsigned webhooks)")
	}
	if strings.TrimSpace(*audience) == "" {
		return errors.New("app serve needs --oidc-audience: the audience your workflows request their OIDC token for")
	}
	if *appID == "" || *keyFile == "" {
		return errors.New("app serve needs --app-id and --private-key-file (the GitHub App's id and private key)")
	}
	pemBytes, err := os.ReadFile(expandHome(*keyFile))
	if err != nil {
		return fmt.Errorf("private key: %w", err)
	}
	var eventsToken string
	switch {
	case strings.TrimSpace(*eventsURL) != "" && *eventsTokenFile == "":
		return errors.New("app serve --events-url needs --events-token-file: the file holding the bearer token sent with the events")
	case strings.TrimSpace(*eventsURL) != "":
		b, err := os.ReadFile(expandHome(*eventsTokenFile))
		if err != nil {
			return fmt.Errorf("events token: %w", err)
		}
		eventsToken = strings.TrimRight(string(b), "\r\n")
	case *eventsTokenFile != "":
		fmt.Fprintln(errw, "app serve: --events-token-file is set but --events-url is not; no events are sent")
	}

	srv, err := appsvc.New(appsvc.Config{
		AppID: *appID, PrivateKeyPEM: string(pemBytes), WebhookSecret: secret,
		DataDir:   expandHome(firstNonEmpty(*dataDir, brand.ConfigDir+"/data")),
		GitHubAPI: *api, Issuer: *issuer, Audience: *audience, TrustProxy: *trustProxy,
		SetupPRLimit: *setupLimit, WorkflowRef: *workflowRef, BadgeBaseURL: *badgeBase, DocsURL: *docsURL,
		EventsURL: *eventsURL, EventsToken: eventsToken,
		Log: log.New(errw, "app serve: ", log.LstdFlags),
	})
	if err != nil {
		return err
	}
	defer srv.Close()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "GitHub App service on http://%s (POST /webhook, POST /token, GET /healthz); installations in %s\n", ln.Addr(), srv.Store().Path())
	return srv.Serve(ctx, ln)
}
