package shop

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
)

func save(db *sql.DB, path, tmp string, body []byte, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return err
	}
	// Best effort: a leftover temporary file is harmless.
	_ = os.Remove(tmp)
	_, err := db.Exec("UPDATE stats SET hits = hits + 1")
	return err
}
