package events

import (
	"context"

	"github.com/redis/go-redis/v9"
)

func Publish(ctx context.Context, r *redis.Client, id string) error {
	return r.XAdd(ctx, &redis.XAddArgs{Stream: "events", Values: map[string]any{"id": id}}).Err() // expect-finding
}
