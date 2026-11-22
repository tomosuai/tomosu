import redis
from cachetools import TTLCache

r = redis.Redis(host="cache", socket_timeout=1)
local = TTLCache(maxsize=1000, ttl=60)


def prices(skus):
    return dict(zip(skus, r.mget([f"price:{s}" for s in skus])))


def warm(skus):
    pipe = r.pipeline()
    for sku in skus:
        pipe.get(f"price:{sku}")
    return pipe.execute()


def recent(skus):
    out = []
    for sku in skus:
        out.append(local.get(sku))
    return out
