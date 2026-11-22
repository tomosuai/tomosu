package shop

import (
	"net/http"
	"strconv"
)

type logger interface{ Debugf(format string, args ...any) }

// The handler hands the error to a responder, which writes the 500.
func showOrder(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil {
		writeProblem(w, http.StatusBadRequest, err)
		return
	}
	_ = id
}

// The failure is mapped to a 404 by a call that names what it reports.
func showInvoice(w http.ResponseWriter, r *http.Request) {
	if _, err := loadInvoice(r.URL.Path); err != nil {
		respondNotFound(w)
		return
	}
}

// The error is kept and returned after the loop.
func flushAll(queues []string) error {
	var firstErr error
	for _, q := range queues {
		if err := flush(q); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// A debug-level log still records the failure.
func warmCache(l logger, key string) {
	if _, err := loadInvoice(key); err != nil {
		l.Debugf("warm cache %s failed", key)
	}
}

func writeProblem(w http.ResponseWriter, code int, err error) { http.Error(w, err.Error(), code) }
func respondNotFound(w http.ResponseWriter)                     { w.WriteHeader(http.StatusNotFound) }
func loadInvoice(string) (string, error)                         { return "", nil }
func flush(string) error                                         { return nil }
