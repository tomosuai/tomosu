package shop

import (
	"database/sql"
	"net/http"

	"github.com/redis/go-redis/v9"
)

func orders(w http.ResponseWriter, r *http.Request) {
	db, _ := sql.Open("postgres", "postgres://orders") // expect-finding
	defer db.Close()
	rdb := redis.NewClient(&redis.Options{Addr: "cache:6379"}) // expect-finding
	defer rdb.Close()
	tr := &http.Transport{MaxIdleConns: 10} // expect-finding
	_ = tr
}
