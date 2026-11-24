package store

import "database/sql"

func Open(dsn string) (*sql.DB, error) {
	db, err := sql.Open("pgx", dsn) // expect-finding
	if err != nil {
		return nil, err
	}
	db.SetConnMaxLifetime(0)
	return db, nil
}
