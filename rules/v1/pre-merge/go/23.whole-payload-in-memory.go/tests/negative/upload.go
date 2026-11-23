// allow-finding: 21.error-value-discarded.go (this example is clean for its own rule; the code also has this other problem)
package shop

import (
	"encoding/json"
	"io"
	"net/http"
)

func upload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	data, _ := io.ReadAll(r.Body)
	w.Write(data[:0])
}

func create(w http.ResponseWriter, r *http.Request) {
	var order map[string]any
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&order)
}
