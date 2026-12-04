// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghapp

import (
	"context"
	"errors"
	"net/url"
	"strings"
)

// ErrNoAccount means GitHub has no user or organisation by that name.
var ErrNoAccount = errors.New("no such GitHub account")

// NormalizeOrg turns what someone typed for an organisation into its GitHub
// name: it accepts "acme", "@acme", "github.com/acme" or a full address.
func NormalizeOrg(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://", "http://", "www."} {
		s = strings.TrimPrefix(s, p)
	}
	if i := strings.Index(s, "github.com/"); i >= 0 {
		s = s[i+len("github.com/"):]
	}
	s = strings.TrimPrefix(s, "orgs/")
	s = strings.TrimPrefix(s, "@")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// Account looks up a GitHub account by name and returns its exact name and
// type ("Organization" or "User"). It needs no sign-in.
func (c *Client) Account(ctx context.Context, name string) (login, kind string, err error) {
	var r struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	}
	if err := c.send(ctx, "GET", c.Hosts.API+"/users/"+url.PathEscape(name), "", nil, nil, &r); err != nil {
		var ge *Error
		if errors.As(err, &ge) && ge.Status == 404 {
			return "", "", ErrNoAccount
		}
		return "", "", err
	}
	return r.Login, r.Type, nil
}
