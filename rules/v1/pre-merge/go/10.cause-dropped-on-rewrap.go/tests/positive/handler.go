package gateway

import (
	"database/sql"
	"fmt"
)

// A deferred recover elsewhere in the function does not hide an ordinary rewrap.
func fetchQuota(db *sql.DB, user string) (n int, out error) {
	defer func() {
		if r := recover(); r != nil {
			out = fmt.Errorf("quota lookup crashed: %v", r)
		}
	}()
	if err := db.QueryRow("SELECT n FROM quota WHERE u = $1", user).Scan(&n); err != nil {
		return 0, fmt.Errorf("quota for %s: %v", user, err) // expect-finding
	}
	return n, nil
}
