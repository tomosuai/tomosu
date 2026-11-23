package shop

import (
	"log"
	"net/http"
)

func checkout(w http.ResponseWriter, r *http.Request) {
	if err := charge(r); err != nil {
		log.Printf("checkout failed: %v", err) // expect-finding
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func charge(r *http.Request) error { return nil }
