import redis

cache = redis.Redis()


def top_products(db):
    value = cache.get("top")
    if value is None:  # expect-finding
        value = db.expensive_query()
        cache.setex("top", 60, value)
    return value


async def profile(rc, db, uid):
    data = await rc.get(f"user:{uid}")
    if not data:
        data = await db.load_user(uid)
    return data
