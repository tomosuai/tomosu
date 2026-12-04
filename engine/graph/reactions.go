// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"fmt"
	"time"
)

// Reactions people can give a recommendation.
const (
	ReactionAccepted = "accepted"
	ReactionRejected = "rejected"
	// ReactionReopened is recorded by the engine, not a person: Tomosu cloud
	// judged that the accepted fix made production worse (fix safety), so the
	// finding is open again. It undoes the Accept for every list.
	ReactionReopened = "reopened"
)

// RejectReasons are the reason categories a Reject may carry. Only the
// category ever leaves the organization as a learning signal; a free-text
// note stays here.
var RejectReasons = []string{"not-applicable", "handled-elsewhere", "fix-wrong", "false-positive", "other"}

// ValidReason reports whether r is a known reject reason ("" is allowed).
func ValidReason(r string) bool {
	if r == "" {
		return true
	}
	for _, x := range RejectReasons {
		if x == r {
			return true
		}
	}
	return false
}

// Reaction is one recorded Accept or Reject.
type Reaction struct {
	FindingID string    `json:"finding_id"`
	CheckID   string    `json:"check_id"`
	Reaction  string    `json:"reaction"`
	Reason    string    `json:"reason,omitempty"`
	Note      string    `json:"note,omitempty"`
	Source    string    `json:"source,omitempty"` // ui, cli, api
	At        time.Time `json:"at"`
}

// AddReaction records a reaction.
func (s *Store) AddReaction(r Reaction) error {
	if r.Reaction != ReactionAccepted && r.Reaction != ReactionRejected && r.Reaction != ReactionReopened {
		return fmt.Errorf("reaction must be %q or %q", ReactionAccepted, ReactionRejected)
	}
	if !ValidReason(r.Reason) {
		return fmt.Errorf("unknown reason %q", r.Reason)
	}
	if r.At.IsZero() {
		r.At = time.Now()
	}
	_, err := s.db.Exec(`INSERT INTO reactions(finding_id, check_id, reaction, reason, note, source, at) VALUES(?,?,?,?,?,?,?)`,
		r.FindingID, r.CheckID, r.Reaction, r.Reason, r.Note, r.Source, r.At.UnixMilli())
	return err
}

// LatestReactions returns the latest reaction per finding. A finding whose
// latest reaction is "reopened" has none: it is open again.
func (s *Store) LatestReactions() (map[string]Reaction, error) {
	all, err := s.latest()
	if err != nil {
		return nil, err
	}
	for id, r := range all {
		if r.Reaction == ReactionReopened {
			delete(all, id)
		}
	}
	return all, nil
}

// Reopened returns the findings reopened since their last Accept or Reject,
// with the reason in the note.
func (s *Store) Reopened() (map[string]Reaction, error) {
	all, err := s.latest()
	if err != nil {
		return nil, err
	}
	for id, r := range all {
		if r.Reaction != ReactionReopened {
			delete(all, id)
		}
	}
	return all, nil
}

func (s *Store) latest() (map[string]Reaction, error) {
	rows, err := s.db.Query(`SELECT finding_id, check_id, reaction, reason, note, source, at FROM reactions ORDER BY at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Reaction{}
	for rows.Next() {
		var r Reaction
		var at int64
		if err := rows.Scan(&r.FindingID, &r.CheckID, &r.Reaction, &r.Reason, &r.Note, &r.Source, &at); err != nil {
			return nil, err
		}
		r.At = time.UnixMilli(at).UTC()
		out[r.FindingID] = r
	}
	return out, rows.Err()
}

// DeleteReactions forgets every reaction to the findings in ids, for a
// repository or branch removed from the app. It returns how many findings
// had reactions.
func (s *Store) DeleteReactions(ids map[string]bool) (int, error) {
	n := 0
	for id := range ids {
		res, err := s.db.Exec(`DELETE FROM reactions WHERE finding_id=?`, id)
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	return n, nil
}
