// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/tomosuai/tomosu/engine/mcp"
)

// Over HTTP the caller is on another computer, and this server's files,
// sign-ins and settings are not theirs. Only what the engine itself does for
// the caller's key is offered, listed here: a tool that is not listed is not
// offered over HTTP, so a new tool stays out until someone adds it.

// httpTool is what of a tool is offered over HTTP.
type httpTool struct {
	actions []string // the actions offered; nil: all of them
	without []string // arguments left out: they name files on this computer
}

var mcpOverHTTP = map[string]httpTool{
	"health":            {},
	"otel_setup":        {without: []string{"receive"}},
	"otel_verify":       {},
	"connect_code_host": {actions: []string{"test"}, without: []string{"secret_file", "client_id", "url", "org"}},
	"ingest":            {},
	"scan":              {without: []string{"path", "diff", "host", "include_tests", "on_engine", "min_severity", "limit"}},
	"scans":             {},
	"findings":          {},
	"finding":           {without: []string{"path"}},
	"fix":               {without: []string{"path"}},
	"autofix":           {},
	"fix_prs":           {},
	"fix_timeline":      {},
	"services":          {},
	"service":           {},
	"graph":             {},
	"rules_catalog":     {actions: []string{"list", "show"}},
	"rule_customize":    {actions: []string{"list", "customize", "rollback"}, without: []string{"file"}},
	"contribute":        {actions: []string{"queue", "list", "correct", "propose", "plan", "apply"}, without: []string{"path", "signoff"}},
	"agent":             {actions: []string{"status", "ask", "schedule", "budget"}, without: []string{"since"}},
	"memory":            {actions: []string{"reset"}},
	"dashboard":         {},
	"settings":          {actions: []string{"list", "get", "set", "models", "test_index_store", "restart"}, without: []string{"config"}},
	"keys":              {},
	"unlock_link":       {},
	"cloud":             {actions: []string{"sync", "backfill", "logout"}, without: []string{"provider"}},
	"prorules":          {},
	"profile":           {},
}

// overHTTP is t as offered over HTTP, or false when it is not.
func overHTTP(t toolSpec) (toolSpec, bool) {
	h, ok := mcpOverHTTP[t.name]
	if !ok {
		return t, false
	}
	var ps []tparam
	for _, p := range t.params {
		if contains(h.without, p.name) {
			continue
		}
		if p.name == "action" && h.actions != nil {
			p.enum = h.actions
			p.desc = strings.Join(h.actions, ", ")
		}
		ps = append(ps, p)
	}
	t.params = ps
	return t, true
}

// errBadKey is a key the engine does not know.
var errBadKey = errors.New("the engine does not accept this access key")

// checkKey asks the engine what key may do. The engine must say so itself:
// on its own computer it can answer reads without a key, so a read that
// works proves nothing. Anything unclear is refused.
func (e *mcpEnv) checkKey(key string) (scope string, err error) {
	var me struct {
		KeyScope *string `json:"key_scope"`
	}
	if err := newEngineClient(e.base, key).get("/api/auth/me", &me); err != nil {
		return "", err
	}
	if me.KeyScope == nil {
		return "", fmt.Errorf("the engine at %s is older than this server and cannot check keys: update it", e.base)
	}
	if scopeRank(*me.KeyScope) == 0 {
		return "", errBadKey
	}
	return *me.KeyScope, nil
}

// fixOverHTTP records Accept and Reject on the engine only. The commands
// behind the fix tool also write to this computer (its checkout, its own
// list of decisions), which over HTTP is not the caller's.
func fixOverHTTP(ctx context.Context, e *mcpEnv, a targs) (*mcp.Result, error) {
	id := a.s("id")
	e.mu.Lock()
	defer e.mu.Unlock()
	cl := newEngineClient(e.base, keyFrom(ctx))
	if a.s("action") == "accept" {
		if !a.b("pull_request") {
			return nil, fmt.Errorf("over HTTP there is no checkout to write to: pass pull_request: true to open the fix as a pull request")
		}
		var out strings.Builder
		if err := acceptOnEngine(&out, cl, id, "", false); err != nil {
			return nil, err
		}
		return textResult(strings.TrimSpace(out.String())), nil
	}
	if err := cl.post("/api/findings/"+url.PathEscape(id)+"/reject", url.Values{"reason": {a.s("reason")}, "source": {"cli"}}, nil); err != nil {
		return nil, err
	}
	return textResult(id + " rejected; it will not be shown again unless the code changes"), nil
}
