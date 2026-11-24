import time

from redis.cluster import RedisCluster
from redis.exceptions import TryAgainError

client = RedisCluster(host="cache", port=6379)


def add_item(cart_id, sku):
    for attempt in range(5):
        try:
            client.hincrby(f"cart:{cart_id}", sku, 1)
            return
        except TryAgainError:
            time.sleep(min(0.05 * 2 ** attempt, 1))
    raise RuntimeError("cache busy")
