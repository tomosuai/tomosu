package jobs

import (
	"context"
	"database/sql"
)

func Claim(ctx context.Context, tx *sql.Tx) (*sql.Rows, error) {
	return tx.QueryContext(ctx, "SELECT id FROM jobs WHERE state = 'new' FOR UPDATE NOWAIT") // expect-finding
}
