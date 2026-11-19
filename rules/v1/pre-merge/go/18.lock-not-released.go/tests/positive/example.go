package shop

import (
	"errors"
	"sync"
)

type Cache struct {
	mu   sync.Mutex
	rw   sync.RWMutex
	data map[string]string
}

func (c *Cache) Set(k, v string) error {
	c.mu.Lock() // expect-finding
	if v == "" {
		return errors.New("empty value")
	}
	c.data[k] = v
	c.mu.Unlock()
	return nil
}

func (c *Cache) Get(k string) (string, error) {
	c.rw.RLock() // expect-finding
	v, ok := c.data[k]
	if !ok {
		return "", errors.New("missing")
	}
	c.rw.RUnlock()
	return v, nil
}
