package shop

import (
	"net/http"
	"sync"
)

var carts = map[string]int{}
var mu sync.Mutex

func add(w http.ResponseWriter, r *http.Request) {
	mu.Lock()
	defer mu.Unlock()
	carts[r.URL.Query().Get("id")]++
}

func load() {
	carts["boot"] = 1
}
