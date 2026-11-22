from redis.cluster import RedisCluster

rc = RedisCluster(host="redis", port=6379)


def cart(user):
    return rc.mget(f"cart:{{{user}}}", f"prices:{{{user}}}")


def one(user):
    return rc.get(f"cart:{user}")
