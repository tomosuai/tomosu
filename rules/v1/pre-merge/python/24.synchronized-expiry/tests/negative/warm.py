import random

import redis

r = redis.Redis()


def warm(prices):
    pipe = r.pipeline()
    for sku, price in prices.items():
        pipe.setex(f"price:{sku}", 300 + random.randint(0, 60), price)
    pipe.execute()


def remember(sku, price):
    r.setex(f"price:{sku}", 300, price)
