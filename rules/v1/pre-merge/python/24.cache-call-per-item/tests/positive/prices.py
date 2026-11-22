import redis

r = redis.Redis(host="cache", socket_timeout=1)


def prices(skus):
    out = {}
    for sku in skus:
        out[sku] = r.get(f"price:{sku}")  # expect-finding
    return out


def remember(skus):
    for sku in skus:
        r.setex(f"seen:{sku}", 3600, 1)  # expect-finding
