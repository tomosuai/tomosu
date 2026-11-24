import redis

r = redis.Redis(host="cache")


def publish(event):
    r.xadd("events", {"type": event["type"], "id": event["id"]})  # expect-finding
