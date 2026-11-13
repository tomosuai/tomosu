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
	c.mu.Lock()
	defer c.mu.Unlock()
	if v == "" {
		return errors.New("empty value")
	}
	c.data[k] = v
	return nil
}

func (c *Cache) Get(k string) (string, error) {
	c.rw.RLock()
	defer c.rw.RUnlock()
	v, ok := c.data[k]
	if !ok {
		return "", errors.New("missing")
	}
	return v, nil
}

func (c *Cache) Len() int {
	return len(c.data)
}
