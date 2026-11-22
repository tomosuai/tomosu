package shop

import (
	"net/http"
	"time"
)

func fetch(c *http.Client, url string) (*http.Response, error) {
	var last error
	for attempt := 0; attempt < 5; attempt++ { // expect-finding
		resp, err := c.Get(url)
		if err == nil && resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		if err == nil {
			resp.Body.Close()
		}
		last = err
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	return nil, last
}
