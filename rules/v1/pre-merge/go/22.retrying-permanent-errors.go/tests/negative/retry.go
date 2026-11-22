// allow-finding: 23.response-body-not-closed.go (a 5xx body is not closed before the next attempt)
package shop

import (
	"errors"
	"net/http"
	"time"
)

var errPermanent = errors.New("permanent")

func fetch(c *http.Client, url string) (*http.Response, error) {
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		resp, err := c.Get(url)
		if err == nil && resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		if err == nil && resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 {
			resp.Body.Close()
			return nil, errPermanent
		}
		last = err
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	return nil, last
}
