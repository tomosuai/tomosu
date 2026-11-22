package shop

import (
	"database/sql"
	"encoding/json"
	"os"
)

func save(db *sql.DB, path string, body []byte, v any) {
	json.Unmarshal(body, v) // expect-finding
	os.WriteFile(path, body, 0o600) // expect-finding
	db.Exec("UPDATE stats SET hits = hits + 1") // expect-finding
}
