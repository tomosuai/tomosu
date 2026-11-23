package users

import (
	"context"
	"database/sql"
)

func Page(ctx context.Context, db *sql.DB, n int) (*sql.Rows, error) {
	return db.QueryContext(ctx, "SELECT id, email FROM users LIMIT 100 OFFSET $1", n*100) // expect-finding
}
