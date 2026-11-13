package shop

import (
	"encoding/json"
	"net/http"
)

func stream(url string) (*json.Decoder, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(resp.Body)
	return dec, nil
}
