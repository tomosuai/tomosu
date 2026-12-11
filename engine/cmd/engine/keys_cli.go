// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// keys: access keys for scripts, CI and installs, managed from the engine's
// computer (the same keys as Settings → Access keys in the console).

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os/user"
	"text/tabwriter"
	"time"

	"github.com/tomosuai/tomosu/engine/accesskeys"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

func runKeys(args []string, out, errw io.Writer) error {
	usage := usageError{fmt.Sprintf("usage: %[1]s keys create --name NAME [--scope read|write|admin] [--expires 30d|DATE] [--json] | %[1]s keys list [--json] | %[1]s keys revoke ID-OR-NAME", brand.BinaryName)}
	if len(args) == 0 {
		return usage
	}
	if args[0] == "generate" { // development signing keys
		return keysGenerate(args[1:], out)
	}
	if wantsEngine(args[1:]) { // Settings → Access keys on a running engine
		return keysOnEngine(args[0], args[1:], out)
	}
	fs := flag.NewFlagSet("keys "+args[0], flag.ContinueOnError)
	ef := addEngineFlags(fs)
	cf := configFlag(fs)
	name := fs.String("name", "", "what the key is for, such as CI or installer")
	scope := fs.String("scope", accesskeys.ScopeAdmin, "create: what the key may do: read, write (also act on findings) or admin (everything)")
	expires := fs.String("expires", "never", "create: when the key stops working: a number of days (30d), a date (2027-01-31) or never")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parseAnywhere(fs, args[1:])
	if err != nil {
		return err
	}
	if _, err := agentConfig(fs, *cf, errw); err != nil {
		return err
	}
	st := accesskeys.Open(ef.dir())
	by := "terminal"
	if u, err := user.Current(); err == nil && u.Username != "" {
		by = "terminal (" + u.Username + ")"
	}
	logAccess := func(detail string) {
		logEvents(ef.dir(), nil, events.Event{Kind: events.KindAccess, Label: "access", Source: "terminal", Actor: by, Detail: detail})
	}
	switch args[0] {
	case "create":
		if *name == "" && len(pos) == 1 {
			*name = pos[0]
		}
		exp, err := accesskeys.ParseExpiry(*expires, time.Now())
		if err != nil {
			return err
		}
		secret, k, err := st.CreateWith(*name, by, *scope, exp)
		if err != nil {
			return err
		}
		logAccess("access key created: " + k.Name + " (scope " + k.Scope + ")")
		if *asJSON {
			return json.NewEncoder(out).Encode(map[string]any{"key": secret, "id": k.ID, "name": k.Name, "created": k.Created, "scope": k.Scope, "expires": k.Expires})
		}
		fmt.Fprintf(out, "%s\n\nAccess key %q (id %s). It is shown only now: keep it in your secret store.\n", secret, k.Name, k.ID)
		fmt.Fprintf(out, "Use it as 'Authorization: Bearer <key>', set %s, or type it once on the console's unlock page.\n", brand.Env("UI_TOKEN")+" for the CLI")
		return nil
	case "list":
		ks := st.List()
		if *asJSON {
			return json.NewEncoder(out).Encode(map[string]any{"keys": ks})
		}
		if len(ks) == 0 {
			fmt.Fprintf(out, "No access keys. Create one with: %s keys create --name CI\n", brand.BinaryName)
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tKEY\tCREATED\tBY\tLAST USED\tSCOPE\tEXPIRES")
		for _, k := range ks {
			used := "never"
			if k.LastUsed != nil {
				used = k.LastUsed.Local().Format("2006-01-02 15:04")
			}
			exp := "never"
			if k.Expires != nil {
				exp = k.Expires.Local().Format(time.DateOnly)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s…\t%s\t%s\t%s\t%s\t%s\n", k.ID, k.Name, k.Prefix, k.Created.Local().Format(time.DateOnly), k.CreatedBy, used, k.Scope, exp)
		}
		return tw.Flush()
	case "revoke":
		if len(pos) != 1 {
			return usage
		}
		k, ok, err := st.Revoke(pos[0])
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no access key with id or name %q (see %s keys list)", pos[0], brand.BinaryName)
		}
		logAccess("access key revoked: " + k.Name)
		fmt.Fprintf(out, "Revoked %q. It stops working immediately.\n", k.Name)
		return nil
	}
	return usage
}
