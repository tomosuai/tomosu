package shop

import (
	"context"

	"github.com/redis/go-redis/v9"
)

func prices(ctx context.Context, rdb *redis.Client, skus []string) map[string]string {
	out := map[string]string{}
	for _, sku := range skus {
		v, _ := rdb.Get(ctx, "price:"+sku).Result() // expect-finding
		out[sku] = v
	}
	return out
}
