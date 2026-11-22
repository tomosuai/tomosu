package ledger

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
)

func Migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE accounts SET kind = 'basic' WHERE kind IS NULL"); err != nil {
		return err
	}
	return tx.Commit()
}

func Transfer(ctx context.Context, db *sql.DB, src, dst string, amount int) error {
	for attempt := 0; attempt < 5; attempt++ {
		err := transferOnce(ctx, db, src, dst, amount)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgerrcode.SerializationFailure {
			continue
		}
		return err
	}
	return errors.New("transfer kept conflicting")
}

func transferOnce(ctx context.Context, db *sql.DB, src, dst string, amount int) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE accounts SET balance = balance - $1 WHERE id = $2", amount, src); err != nil {
		return err
	}
	return tx.Commit()
}
