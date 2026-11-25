package report

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

var ErrTooSlow = errors.New("report too slow")

func MonthTotal(ctx context.Context, db *sql.DB, month string) (int64, error) {
	var total int64
	err := db.QueryRowContext(ctx, "SELECT sum(amount) FROM payments WHERE month = $1", month).Scan(&total)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "57014" {
			return 0, ErrTooSlow
		}
		return 0, err
	}
	return total, nil
}
