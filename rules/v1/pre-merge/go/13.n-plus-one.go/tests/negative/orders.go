// allow-finding: 21.error-value-discarded.go (this example is clean for its own rule; the code also has this other problem)
package shop

import (
	"database/sql"

	"github.com/lib/pq"
)

func totals(db *sql.DB, ids []int64) (map[int64]int, error) {
	rows, err := db.Query("SELECT order_id, count(*) FROM lines WHERE order_id = ANY($1) GROUP BY 1", pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		rows.Scan(&id, &n)
		out[id] = n
	}
	return out, rows.Err()
}
