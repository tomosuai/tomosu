package shop

import (
	"database/sql"
	"net/http"
)

func price(db *sql.DB, w http.ResponseWriter, r *http.Request) {
	req, _ := http.NewRequest("GET", "https://pricing.internal/q", nil) // expect-finding
	_ = req
	rows, _ := db.Query("SELECT price FROM items WHERE sku = $1", r.URL.Query().Get("sku")) // expect-finding
	defer rows.Close()
	db.Exec("UPDATE stats SET hits = hits + 1") // expect-finding
}
