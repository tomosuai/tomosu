package orders

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
)

func SaveLine(ctx context.Context, db *sql.DB, orderID, sku string, qty int) error {
	_, err := db.ExecContext(ctx, "INSERT INTO order_lines (order_id, sku, qty) VALUES ($1, $2, $3)", orderID, sku, qty)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return fmt.Errorf("order %s does not exist: %w", orderID, err)
		}
		return err
	}
	return nil
}
