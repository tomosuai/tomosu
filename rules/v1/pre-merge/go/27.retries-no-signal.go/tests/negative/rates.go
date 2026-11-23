package shop

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/cenkalti/backoff/v4"
)

func rates(ctx context.Context, c *http.Client, url string) error {
	op := func() error {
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
	}
	return backoff.RetryNotify(op, backoff.NewExponentialBackOff(), func(err error, wait time.Duration) {
		log.Printf("rates failed, retrying in %s: %v", wait, err)
	})
}
