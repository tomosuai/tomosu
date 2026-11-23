package rates

import (
	"net/http"
	"sync"
)

type Cache struct {
	mu    sync.Mutex
	rates map[string]*http.Response
}

func (c *Cache) Get(client *http.Client, cur string) (*http.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.rates[cur]; ok {
		return r, nil
	}
	r, err := client.Get("https://rates.example.invalid/" + cur) // expect-finding
	if err != nil {
		return nil, err
	}
	c.rates[cur] = r
	return r, nil
}
