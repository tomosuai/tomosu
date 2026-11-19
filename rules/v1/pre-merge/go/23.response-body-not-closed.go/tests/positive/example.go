package shop

import (
	"io"
	"net/http"
)

func quote(sku string) ([]byte, error) {
	resp, err := http.Get("https://pricing.internal/quote/" + sku) // expect-finding
	if err != nil {
		return nil, err
	}
	return io.ReadAll(resp.Body)
}

func charge(c *http.Client, req *http.Request) (int, error) {
	resp, err := c.Do(req) // expect-finding
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, nil
}
