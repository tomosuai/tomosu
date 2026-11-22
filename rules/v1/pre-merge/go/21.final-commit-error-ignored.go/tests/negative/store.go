package shop

import (
	"bufio"
	"database/sql"
)

func save(tx *sql.Tx, w *bufio.Writer) error {
	defer tx.Rollback()
	if err := w.Flush(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}
