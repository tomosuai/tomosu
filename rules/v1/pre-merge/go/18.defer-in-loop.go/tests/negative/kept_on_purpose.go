package shop

import (
	"context"
	"sync"
	"time"
)

func dialEach(parent context.Context, hosts []string, wg *sync.WaitGroup) {
	ctx := parent
	for i, h := range hosts {
		if i == 0 || h != hosts[i-1] {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(parent, time.Second)
			defer cancel()
		}
		wg.Add(1)
		defer wg.Done()
	}
	_ = ctx
}
