package shop

import (
	"encoding/json"
	"fmt"
	"net/http"
)

type Rate struct{ Value float64 }

func rate(c *http.Client, req *http.Request) (Rate, error) {
	var r Rate
	res, err := c.Do(req)
	if err != nil {
		return r, fmt.Errorf("rate: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return r, fmt.Errorf("rate: status %d", res.StatusCode)
	}
	err = json.NewDecoder(res.Body).Decode(&r)
	return r, err
}
