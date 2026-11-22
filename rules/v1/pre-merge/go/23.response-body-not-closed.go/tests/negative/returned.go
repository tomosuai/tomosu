package shop

import "net/http"

// The response goes straight back to the caller, who closes its body.
func quote(c *http.Client, req *http.Request) (*http.Response, error) {
	return c.Do(req)
}
