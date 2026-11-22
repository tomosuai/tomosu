package shop

import "sync"

var pool = sync.Pool{New: func() any { return new([]byte) }}

func encodeAll(items []string) {
	for range items {
		buf := pool.Get().(*[]byte)
		pool.Put(buf)
	}
}
