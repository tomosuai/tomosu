// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package sqlitespace gives disk space back when the engine's SQLite
// databases delete rows.
//
// SQLite keeps the pages of deleted rows inside the file and reuses them, so
// a file never shrinks on its own: after a burst of telemetry it stays at its
// largest size even once retention has deleted everything. In incremental
// auto-vacuum mode the free pages can be cut off the end of the file, and a
// WAL checkpoint with TRUNCATE empties the write-ahead log.
package sqlitespace

import (
	"context"
	"database/sql"
)

// autoVacuumIncremental is PRAGMA auto_vacuum's value for INCREMENTAL.
const autoVacuumIncremental = 2

// Incremental switches db to incremental auto-vacuum. A database created
// before this needs one full VACUUM, which rewrites the file (it can take a
// while on a large one and needs as much free disk as the file's size).
// converted reports that it ran. An error leaves the database as it was,
// still working; the switch is tried again the next time it is opened.
func Incremental(ctx context.Context, db *sql.DB) (converted bool, err error) {
	// The pragma only sticks once VACUUM runs on the same connection.
	c, err := db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer c.Close()
	var mode int
	if err := c.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return false, err
	}
	if mode == autoVacuumIncremental {
		return false, nil
	}
	if _, err := c.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
		return false, err
	}
	if _, err := c.ExecContext(ctx, `VACUUM`); err != nil {
		return false, err
	}
	return true, nil
}

// Reclaim cuts the free pages off the end of the file and empties the
// write-ahead log. Run it after deleting rows. On a database not yet in
// incremental mode it only checkpoints.
func Reclaim(ctx context.Context, db *sql.DB) error {
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	// Stepped to the end: the pragma frees pages as it is stepped.
	rows, err := c.QueryContext(ctx, `PRAGMA incremental_vacuum`)
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	if err := rows.Close(); err != nil {
		return err
	}
	// Readers still holding the log only make the checkpoint partial
	// (busy=1); that is not an error, the next run finishes it.
	var busy, logPages, done int
	return c.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &done)
}
