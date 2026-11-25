package accounts

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

var ErrTaken = errors.New("email already registered")

func Register(ctx context.Context, db *sql.DB, email, name string) error {
	_, err := db.ExecContext(ctx, "INSERT INTO accounts (email, name) VALUES ($1, $2)", email, name)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			var existing string
			if err := db.QueryRowContext(ctx, "SELECT name FROM accounts WHERE email = $1", email).Scan(&existing); err != nil {
				return err
			}
			if existing == name {
				return nil
			}
			return ErrTaken
		}
		return err
	}
	return nil
}
