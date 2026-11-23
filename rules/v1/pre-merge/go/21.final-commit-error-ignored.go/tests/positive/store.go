package shop

import (
	"bufio"
	"database/sql"
)

func save(tx *sql.Tx, w *bufio.Writer) {
	defer tx.Commit() // expect-finding
	defer w.Flush() // expect-finding
}
