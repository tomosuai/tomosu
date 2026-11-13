import redis

cache = redis.Redis()


def top_products(db):
    value = cache.get("top")
    if value is None:
        with cache.lock("top:refill", timeout=10):
            value = cache.get("top")
            if value is None:
                value = db.expensive_query()
                cache.setex("top", 60, value)
    return value


def settings(store):
    value = store.get("x")
    if value is None:
        value = 1
    return value
