package cache

import (
	"context"

	"github.com/redis/go-redis/v9"
)

func ResetPrices(ctx context.Context, rdb *redis.Client) error {
	iter := rdb.Scan(ctx, 0, "prices:*", 500).Iterator()
	for iter.Next(ctx) {
		rdb.Unlink(ctx, iter.Val())
	}
	return iter.Err()
}
