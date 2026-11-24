import redis
from redis.cluster import RedisCluster

sessions = RedisCluster(host="sessions.abc123.clustercfg.use1.cache.amazonaws.com", port=6379, ssl=True)
carts = redis.from_url("redis://cache:6379/0")
primary = redis.Redis(host="sessions.abc123.ng.0001.use1.cache.amazonaws.com", port=6379)
