package report

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

func MonthlyTotals(ctx context.Context, db *sql.DB) (*sql.Rows, error) {
	for attempt := 0; attempt < 5; attempt++ {
		rows, err := db.QueryContext(ctx, "SELECT customer_id, sum(amount) FROM payments GROUP BY customer_id")
		if err != nil { // expect-finding
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "57014" {
				continue
			}
			return nil, err
		}
		return rows, nil
	}
	return nil, errors.New("report kept timing out")
}
