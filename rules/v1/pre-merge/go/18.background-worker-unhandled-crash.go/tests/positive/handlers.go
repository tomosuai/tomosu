package shop

import "net/http"

func checkout(w http.ResponseWriter, r *http.Request) {
	order := r.URL.Query().Get("order")
	go func() { // expect-finding
		sendReceipt(order)
	}()
	w.WriteHeader(http.StatusAccepted)
}

func sendReceipt(order string) {}
