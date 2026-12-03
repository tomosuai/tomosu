// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/tomosuai/tomosu/engine/pri"
)

// The engine keeps a log of what it sent to Tomosu cloud, at a high level,
// for the audit report: when, what kind of data, and how
// much. It never holds the data itself, and it outlives a sign-out, because
// an audit is about what left the engine.

// Transfer is one thing sent to Tomosu cloud.
type Transfer struct {
	At time.Time `json:"at"`
	// What is the kind of data: "PRI measurements", "Past scans", "Sign-in",
	// "Pro rules request".
	What string `json:"what"`
	// Detail says what it held, in plain words, and how much.
	Detail string `json:"detail"`
	// By is who caused it, "" for the engine's own schedule.
	By string `json:"by,omitempty"`
}

// transfersMax is the most entries kept; the oldest go first.
const transfersMax = 5000

// LogTransfer records something sent to Tomosu cloud.
func (s *Store) LogTransfer(t Transfer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ts []Transfer
	_ = s.read("transfers", &ts)
	if t.At.IsZero() {
		t.At = time.Now().UTC()
	}
	ts = append(ts, t)
	if len(ts) > transfersMax {
		ts = ts[len(ts)-transfersMax:]
	}
	_ = s.write("transfers", ts)
}

// Transfers are the entries since a time, newest first.
func (s *Store) Transfers(since time.Time) []Transfer {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ts []Transfer
	_ = s.read("transfers", &ts)
	out := make([]Transfer, 0, len(ts))
	for _, t := range ts {
		if !t.At.Before(since) {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// Transfers are what this engine sent to Tomosu cloud since a time.
func (l *Link) Transfers(since time.Time) []Transfer { return l.store.Transfers(since) }

func targetsWord(repos, services int) string {
	var parts []string
	if repos > 0 {
		parts = append(parts, fmt.Sprintf("%d repositor%s", repos, map[bool]string{true: "y", false: "ies"}[repos == 1]))
	}
	if services > 0 {
		parts = append(parts, fmt.Sprintf("%d service%s", services, map[bool]string{true: "", false: "s"}[services == 1]))
	}
	if len(parts) == 0 {
		return "no targets"
	}
	if len(parts) == 2 {
		return parts[0] + " and " + parts[1]
	}
	return parts[0]
}

// payloadDetail sums up a PRI upload: how many targets of each kind.
func payloadDetail(ts []pri.TargetPayload) string {
	r, sv := 0, 0
	for _, t := range ts {
		if t.Kind == pri.KindRepo {
			r++
		} else {
			sv++
		}
	}
	return "Measurements for " + targetsWord(r, sv) + ": opaque handles and numbers (counts of findings and rules per index). No code, names, paths or secrets."
}

// ErrClosed means no real Tomosu cloud address is set (the build's
// placeholder), so nothing can be sent.
var ErrClosed = errors.New("no Tomosu cloud address is set")

// Identity is this install's random id and the secret salt behind its
// opaque handles and look-alike names. Neither says anything about the
// customer; the salt never leaves the engine.
func (l *Link) Identity() (Identity, error) { return l.store.Identity() }

// SendSignals posts learning signals (package signals) to Tomosu cloud:
// with the sign-in when someone is signed in, otherwise with no account
// (with identity on they still name people). summary says, in plain words, what it held, for
// the audit report.
func (l *Link) SendSignals(ctx context.Context, body any, summary string) error {
	if !l.Open() {
		return ErrClosed
	}
	c, err := l.client()
	if err != nil {
		return err
	}
	token := ""
	if se := l.session(); se != nil {
		token = se.Token
	}
	// Signed with this install's key. Without
	// a key (the identity could not be read) the upload still goes, unsigned,
	// as before; the cloud decides what it accepts.
	var sign func([]byte) map[string]string
	if id, err := l.store.Identity(); err == nil {
		sign = id.Signer(SignalsContext, time.Now)
	}
	ctx, cancel := context.WithTimeout(ctx, 4*l.cfg.Timeout+10*time.Second)
	defer cancel()
	if err := c.doWith(ctx, http.MethodPost, "/api/v1/signals", token, c.maxAttempts, body, nil, sign); err != nil {
		return err
	}
	l.store.LogTransfer(Transfer{What: "Learning signals", Detail: summary})
	return nil
}
