package shop

import (
	"encoding/json"
	"io"
	"net/http"
)

func upload(w http.ResponseWriter, r *http.Request) { // expect-finding
	data, _ := io.ReadAll(r.Body)
	w.Write(data[:0])
}

func create(w http.ResponseWriter, r *http.Request) { // expect-finding
	var order map[string]any
	json.NewDecoder(r.Body).Decode(&order)
}
