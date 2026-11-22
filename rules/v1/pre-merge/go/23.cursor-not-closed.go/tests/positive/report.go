package shop

import "database/sql"

func skus(db *sql.DB) ([]string, error) {
	rows, err := db.Query("SELECT sku FROM items") // expect-finding
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	rows.Close()
	return out, nil
}
