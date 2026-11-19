import redis

r = redis.Redis(host="cache", socket_timeout=0.2)


def get_session(sid):
    try:
        return r.get("session:" + sid)
    except redis.ConnectionError:  # expect-finding
        return None


def remember(sid, data):
    try:
        r.set("session:" + sid, data, ex=3600)
    except redis.RedisError:  # expect-finding
        pass
