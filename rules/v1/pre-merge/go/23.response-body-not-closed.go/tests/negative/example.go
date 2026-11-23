// allow-finding: 01.external-call-timeouts.go (this example is clean for its own rule; the code also has this other problem)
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
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func charge(c *http.Client, req *http.Request) (int, error) {
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

func noRequestHere(cache map[string]string) string {
	return cache["quote"]
}
