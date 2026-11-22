package shop

import (
	"context"

	"github.com/redis/go-redis/v9"
)

func prices(ctx context.Context, rdb *redis.Client, keys []string) ([]any, error) {
	return rdb.MGet(ctx, keys...).Result()
}

func warm(ctx context.Context, rdb *redis.Client, keys []string) error {
	_, err := rdb.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for _, k := range keys {
			pipe.Get(ctx, k)
		}
		return nil
	})
	return err
}
