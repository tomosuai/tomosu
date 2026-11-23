package rates

import (
	"net/http"
	"sync"
)

type Cache struct {
	mu    sync.Mutex
	rates map[string]*http.Response
	c     *http.Client
}

func (c *Cache) Get(cur string) (*http.Response, error) {
	c.mu.Lock()
	r, ok := c.rates[cur]
	c.mu.Unlock()
	if ok {
		return r, nil
	}
	r, err := c.c.Get("https://rates.example.invalid/" + cur)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.rates[cur] = r
	c.mu.Unlock()
	return r, nil
}
