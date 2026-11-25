package cache

import "github.com/redis/go-redis/v9"

func Sessions() *redis.ClusterClient {
	return redis.NewClusterClient(&redis.ClusterOptions{Addrs: []string{"sessions.abc123.clustercfg.use1.cache.amazonaws.com:6379"}})
}

func Local() *redis.Client {
	return redis.NewClient(&redis.Options{Addr: "cache:6379"})
}
