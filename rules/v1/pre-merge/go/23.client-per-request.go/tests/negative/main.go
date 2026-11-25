// allow-finding: E06.pg-53100-53200-53300.pre-merge.go (clean for its own rule; the pool has no SetMaxOpenConns)
package shop

import (
	"database/sql"
	"net/http"
)

type server struct{ db *sql.DB }

func newServer() (*server, error) {
	db, err := sql.Open("postgres", "postgres://orders")
	if err != nil {
		return nil, err
	}
	return &server{db: db}, nil
}

func (s *server) orders(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}
