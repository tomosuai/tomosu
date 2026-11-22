import redis

r = redis.Redis()


def bump(user):
    pipe = r.pipeline(transaction=True)
    pipe.incr(f"visits:{user}")
    pipe.lpush(f"log:{user}", "visit")
    pipe.execute()


def bump_checked(user):
    pipe = r.pipeline(transaction=True)
    pipe.incr(f"visits:{user}")
    results = pipe.execute(raise_on_error=False)
    return [x for x in results if isinstance(x, redis.ResponseError)]
