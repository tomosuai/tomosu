// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// ErrNotEntitled is the cloud's answer to an account without the paid plan
// for fix safety (402): the engine shows its locked cards and sends nothing.
var ErrNotEntitled = errors.New("this Tomosu cloud account does not include fix safety")

// ErrSignedOut is a fix-safety call with nobody signed in.
var ErrSignedOut = errors.New("nobody is signed in to Tomosu cloud")

// SendOutcomes posts what happened to accepted fixes. Codes, stages, times
// and numbers only.
func (l *Link) SendOutcomes(ctx context.Context, body any, summary string) error {
	return l.outcomesCall(ctx, http.MethodPost, "/api/v1/outcomes", body, nil, summary)
}

// FetchVerdicts reads the verdicts since cursor into out.
func (l *Link) FetchVerdicts(ctx context.Context, cursor string, out any) error {
	p := "/api/v1/verdicts"
	if cursor != "" {
		p += "?" + url.Values{"since": {cursor}}.Encode()
	}
	return l.outcomesCall(ctx, http.MethodGet, p, nil, out, "")
}

func (l *Link) outcomesCall(ctx context.Context, method, path string, in, out any, summary string) error {
	if !l.Open() {
		return ErrClosed
	}
	se := l.session()
	if se == nil {
		return ErrSignedOut
	}
	c, err := l.client()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*l.cfg.Timeout+10*time.Second)
	defer cancel()
	err = c.do(ctx, method, path, se.Token, c.maxAttempts, in, out)
	var ce *Error
	if errors.As(err, &ce) && ce.Status == http.StatusPaymentRequired {
		return ErrNotEntitled
	}
	if err == nil && summary != "" {
		l.store.LogTransfer(Transfer{What: "Fix safety", Detail: summary})
	}
	return err
}
