import redis

r = redis.Redis()


def reset_prices():
    for key in r.scan_iter(match="prices:*", count=500):
        r.unlink(key)
