// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"errors"
	"time"

	"github.com/tomosuai/tomosu/engine/prorules"
)

// Where the Pro rules come from, for the status and doctor.
const (
	ProSourceSignIn  = "sign-in"
	ProSourceLicense = "license key"
)

// ErrLicenseRefused is a license key the cloud does not accept (unknown or revoked).
var ErrLicenseRefused = errors.New("the license key (cloud.license_key) is not valid or was revoked: create a new one in Tomosu cloud and set it again")

// ProRules asks Tomosu cloud for the Pro rules of the signed-in account, or,
// with nobody signed in, of the account that owns the license key, encrypted
// to this install's public key. It never
// signs anyone out: a refusal here only means no Pro rules.
func (l *Link) ProRules(ctx context.Context, req prorules.Request) (prorules.Response, error) {
	se := l.session()
	license := l.cfg.LicenseKey
	if se == nil && license == "" {
		return prorules.Response{Status: prorules.AnswerNotEntitled}, nil
	}
	c, err := l.client()
	if err != nil {
		return prorules.Response{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*l.cfg.Timeout+10*time.Second)
	defer cancel()
	var r prorules.Response
	if se != nil {
		err = c.do(ctx, "POST", "/api/v1/rules/pro", se.Token, c.maxAttempts, req, &r)
	} else {
		err = c.doWith(ctx, "POST", "/api/v1/rules/pro", "", c.maxAttempts, req, &r, func([]byte) map[string]string {
			return map[string]string{"Authorization": "License " + license}
		})
		var ce *Error
		if errors.As(err, &ce) && ce.Kind == ErrAuth {
			err = ErrLicenseRefused
		}
	}
	if err == nil && r.Status != prorules.AnswerCurrent {
		l.store.LogTransfer(Transfer{What: "Pro rules request", Detail: "This engine's public install key and the version of Pro rules it has, so the rules can be encrypted for this engine only."})
	}
	return r, err
}

// ProEntitled says Pro rules may be fetched: someone is signed in with a Pro
// plan, or nobody is signed in and a license key is set.
func (l *Link) ProEntitled() bool {
	if l.Off() != "" {
		return false
	}
	st := l.Status()
	if st.SignedIn {
		return st.Plan == PlanPro
	}
	return l.cfg.LicenseKey != ""
}

// ProSource says how Pro rules are fetched: with the sign-in, the license
// key, or neither ("").
func (l *Link) ProSource() string {
	st := l.Status()
	switch {
	case st.SignedIn && st.Plan == PlanPro:
		return ProSourceSignIn
	case !st.SignedIn && l.cfg.LicenseKey != "":
		return ProSourceLicense
	}
	return ""
}
