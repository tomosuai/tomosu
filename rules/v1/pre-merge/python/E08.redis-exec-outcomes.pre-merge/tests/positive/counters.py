import redis

r = redis.Redis()


def bump(user):
    pipe = r.pipeline(transaction=True)
    pipe.incr(f"visits:{user}")
    pipe.lpush(f"log:{user}", "visit")
    pipe.execute(raise_on_error=False)  # expect-finding
