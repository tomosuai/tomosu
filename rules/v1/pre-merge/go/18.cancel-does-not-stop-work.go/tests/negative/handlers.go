// allow-finding: 21.error-value-discarded.go (this example is clean for its own rule; the code also has this other problem)
package shop

import (
	"database/sql"
	"net/http"
)

func price(db *sql.DB, w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://pricing.internal/q", nil)
	_ = req
	rows, _ := db.QueryContext(ctx, "SELECT price FROM items WHERE sku = $1", r.URL.Query().Get("sku"))
	defer rows.Close()
}

func nightly(db *sql.DB) {
	db.Exec("VACUUM")
}
