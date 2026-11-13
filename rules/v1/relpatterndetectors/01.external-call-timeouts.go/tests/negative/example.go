package shop

import (
	"context"
	"net/http"
	"time"
)

func boundedClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second}
}

func quote(ctx context.Context, sku string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://pricing.internal/quote/"+sku, nil)
	if err != nil {
		return nil, err
	}
	c := &http.Client{Timeout: 10 * time.Second}
	return c.Do(req)
}

func notAnHTTPGet(cache map[string]string) string {
	return cache["key"]
}
