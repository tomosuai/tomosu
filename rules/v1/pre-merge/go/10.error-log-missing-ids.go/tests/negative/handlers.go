package shop

import (
	"log/slog"
	"net/http"
)

func checkout(w http.ResponseWriter, r *http.Request) {
	orderID := r.URL.Query().Get("order")
	if err := charge(r); err != nil {
		slog.Error("checkout failed", "order_id", orderID, "request_id", r.Header.Get("X-Request-Id"), "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func charge(r *http.Request) error { return nil }
