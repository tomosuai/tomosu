package shop

import "net/http"

var carts = map[string]int{}
var visits int

func add(w http.ResponseWriter, r *http.Request) {
	carts[r.URL.Query().Get("id")]++ // expect-finding
	visits++ // expect-finding
}

func refresh(ids []string) {
	for _, id := range ids {
		go func(id string) {
			delete(carts, id) // expect-finding
		}(id)
	}
}
