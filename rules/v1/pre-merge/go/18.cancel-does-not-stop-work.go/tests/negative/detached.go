// allow-finding: 18.background-worker-unhandled-crash.go (this example is clean for its own rule; the code also has this other problem)
package shop

import (
	"database/sql"
	"net/http"
)

type api struct{ db *sql.DB }

func (a *api) publish(w http.ResponseWriter, r *http.Request) {
	go func() {
		// Federation runs after the response; it must outlive the request.
		a.db.Exec("UPDATE posts SET federated = true")
	}()
	w.WriteHeader(http.StatusAccepted)
}
