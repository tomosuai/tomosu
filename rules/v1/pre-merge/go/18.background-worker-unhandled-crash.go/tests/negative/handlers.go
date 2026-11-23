package shop

import (
	"log"
	"net/http"
)

func checkout(w http.ResponseWriter, r *http.Request) {
	order := r.URL.Query().Get("order")
	go func() {
		defer func() {
			if p := recover(); p != nil {
				log.Printf("receipt worker panicked: %v", p)
			}
		}()
		sendReceipt(order)
	}()
	w.WriteHeader(http.StatusAccepted)
}

func sendReceipt(order string) {}

func main() {
	go func() { sendReceipt("warmup") }()
}
