// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"path/filepath"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/state"
)

// Reactions recorded from the terminal (`fix accept`, `fix reject`) are kept
// in the engine's state database (table cli_reactions), apart from the running
// engine's own reactions in graph.db: the terminal works with no engine
// running, and the two are read together where both matter. A reactions.jsonl
// from an older version is imported once.

func openReactions(dataDir string) (*state.DB, error) {
	db, err := state.Open(dataDir)
	if err != nil {
		return nil, err
	}
	_ = db.Import("cli_reactions", filepath.Join(dataDir, "reactions.jsonl"), func(tx *sql.Tx, b []byte) error {
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(make([]byte, 64*1024), 4<<20)
		for sc.Scan() {
			var r graph.Reaction
			if json.Unmarshal(sc.Bytes(), &r) != nil || r.FindingID == "" {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO cli_reactions(data) VALUES(?)`, sc.Text()); err != nil {
				return err
			}
		}
		return sc.Err()
	})
	return db, nil
}

func recordReaction(ef engineFlags, r graph.Reaction) error {
	db, err := openReactions(ef.dir())
	if err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO cli_reactions(data) VALUES(?)`, string(b))
	return err
}

// terminalReactions returns every reaction recorded from the terminal, in the
// order they were made.
func terminalReactions(dataDir string) []graph.Reaction {
	db, err := openReactions(dataDir)
	if err != nil {
		return nil
	}
	rows, err := db.Query(`SELECT data FROM cli_reactions ORDER BY id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []graph.Reaction
	for rows.Next() {
		var d string
		var r graph.Reaction
		if rows.Scan(&d) == nil && json.Unmarshal([]byte(d), &r) == nil && r.FindingID != "" {
			out = append(out, r)
		}
	}
	return out
}

// localReactions returns the latest reaction per finding id.
func localReactions(ef engineFlags) map[string]graph.Reaction {
	out := map[string]graph.Reaction{}
	for _, r := range terminalReactions(ef.dir()) {
		out[r.FindingID] = r
	}
	return out
}

func asAgentReactions(rs []graph.Reaction) []agentmem.Reaction {
	var out []agentmem.Reaction
	for _, r := range rs {
		out = append(out, agentmem.Reaction{FindingID: r.FindingID, CheckID: r.CheckID, Reaction: r.Reaction, Reason: r.Reason, At: r.At})
	}
	return out
}
