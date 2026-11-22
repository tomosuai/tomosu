package shop

import "database/sql"

func walkCursor(tx *sql.Tx, out chan<- int64) error {
	for {
		var id int64
		if err := tx.QueryRow(`FETCH NEXT FROM order_ids`).Scan(&id); err != nil {
			return err
		}
		out <- id
	}
}

func readBlob(tx *sql.Tx, fd int, size int) ([]byte, error) {
	var buf []byte
	for len(buf) < size {
		var chunk []byte
		if err := tx.QueryRow("select loread($1, 65536)", fd).Scan(&chunk); err != nil {
			return nil, err
		}
		buf = append(buf, chunk...)
	}
	return buf, nil
}
