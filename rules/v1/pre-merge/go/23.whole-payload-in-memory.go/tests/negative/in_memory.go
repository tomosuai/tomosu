package shop

import (
	"bytes"
	"encoding/json"
	"net/http"
)

type config struct{ Name string }

func reload(w http.ResponseWriter, r *http.Request, cached []byte) {
	var c config
	_ = json.NewDecoder(bytes.NewReader(cached)).Decode(&c)
	w.WriteHeader(http.StatusNoContent)
}
