package shop

import "database/sql"

func totals(db *sql.DB, ids []int64) map[int64]int {
	out := map[int64]int{}
	for _, id := range ids {
		var n int
		db.QueryRow("SELECT count(*) FROM lines WHERE order_id = $1", id).Scan(&n) // expect-finding
		out[id] = n
	}
	return out
}
