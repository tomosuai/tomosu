package shop

import (
	"context"
	"net/http"

	"github.com/cenkalti/backoff/v4"
)

func rates(ctx context.Context, c *http.Client, url string) error {
	return backoff.Retry(func() error { // expect-finding
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return backoff.Permanent(err)
		}
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		return nil
	}, backoff.NewExponentialBackOff())
}
