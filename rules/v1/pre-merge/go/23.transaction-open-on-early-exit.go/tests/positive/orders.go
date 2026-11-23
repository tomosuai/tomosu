package orders

import (
	"context"
	"database/sql"
)

func Place(ctx context.Context, db *sql.DB, id string) error {
	tx, err := db.BeginTx(ctx, nil) // expect-finding
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE stock SET n = n - 1 WHERE id = $1", id); err != nil {
		return err
	}
	return tx.Commit()
}
