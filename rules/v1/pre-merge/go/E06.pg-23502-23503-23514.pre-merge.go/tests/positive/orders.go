package orders

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func SaveLine(ctx context.Context, db *sql.DB, orderID, sku string, qty int) error {
	for attempt := 0; attempt < 3; attempt++ {
		_, err := db.ExecContext(ctx, "INSERT INTO order_lines (order_id, sku, qty) VALUES ($1, $2, $3)", orderID, sku, qty)
		if err != nil { // expect-finding
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				time.Sleep(time.Second)
				continue
			}
			return err
		}
		return nil
	}
	return nil
}
