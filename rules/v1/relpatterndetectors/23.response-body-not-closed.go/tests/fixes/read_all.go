package shop

import (
	"io"
	"net/http"
)

func quote(sku string) ([]byte, error) {
	resp, err := http.Get("https://pricing.internal/quote/" + sku)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(resp.Body)
}
