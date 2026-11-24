import redis

sessions = redis.Redis(host="sessions.abc123.clustercfg.use1.cache.amazonaws.com", port=6379, ssl=True)  # expect-finding
carts = redis.from_url("redis://redis-cluster:6379/0")  # expect-finding
