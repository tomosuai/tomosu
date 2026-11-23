import redis

r = redis.Redis()


def reset_prices():
    r.flushdb()  # expect-finding
