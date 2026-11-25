package cache

import "github.com/redis/go-redis/v9"

func Sessions() *redis.Client {
	return redis.NewClient(&redis.Options{Addr: "sessions.abc123.clustercfg.use1.cache.amazonaws.com:6379"}) // expect-finding
}
