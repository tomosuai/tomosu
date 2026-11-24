import redis

r = redis.Redis(host="cache")


def publish(event):
    r.xadd("events", {"type": event["type"], "id": event["id"]}, maxlen=100_000, approximate=True)


def audit(event):
    r.xadd("audit", {"id": event["id"]}, minid=event["since"])
