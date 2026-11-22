package shop

import "database/sql"

func skus(db *sql.DB) ([]string, error) {
	rows, err := db.Query("SELECT sku FROM items")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
