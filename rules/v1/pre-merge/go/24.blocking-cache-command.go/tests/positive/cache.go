package cache

import (
	"context"

	"github.com/redis/go-redis/v9"
)

func ResetPrices(ctx context.Context, rdb *redis.Client) error {
	return rdb.FlushDB(ctx).Err() // expect-finding
}
