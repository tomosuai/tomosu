package shop

import (
	"database/sql"
	"fmt"
)

func load(db *sql.DB, id string) error {
	if err := db.QueryRow("SELECT 1 WHERE id = $1", id).Scan(new(int)); err != nil {
		return fmt.Errorf("load order %s: %v", id, err) // expect-finding
	}
	return nil
}

func parse(raw string, err error) error {
	return fmt.Errorf("parse %q: %s", raw, err.Error()) // expect-finding
}
