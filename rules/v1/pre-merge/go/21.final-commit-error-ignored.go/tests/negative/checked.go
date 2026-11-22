package shop

import (
	"database/sql"
	"net/http"
)

func rename(db *sql.DB, id int, name string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE orders SET name = $1 WHERE id = $2", name, id); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func stream(w http.ResponseWriter, chunks [][]byte) {
	f := w.(http.Flusher)
	for _, c := range chunks {
		w.Write(c)
		f.Flush()
	}
}
