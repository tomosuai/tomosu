import redis

r = redis.Redis()


def warm(prices):
    for sku, price in prices.items():
        r.setex(f"price:{sku}", 300, price)  # expect-finding
