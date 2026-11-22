package ledger

import (
	"context"
	"database/sql"
)

func Transfer(ctx context.Context, db *sql.DB, src, dst string, amount int) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable}) // expect-finding
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE accounts SET balance = balance - $1 WHERE id = $2", amount, src); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE accounts SET balance = balance + $1 WHERE id = $2", amount, dst); err != nil {
		return err
	}
	return tx.Commit()
}
