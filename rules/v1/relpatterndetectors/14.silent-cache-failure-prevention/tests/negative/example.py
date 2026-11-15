import logging

import redis

log = logging.getLogger(__name__)
r = redis.Redis(host="cache", socket_timeout=0.2)


def get_session(sid):
    try:
        return r.get("session:" + sid)
    except redis.ConnectionError:
        log.warning("session cache unavailable", exc_info=True)
        return None


def load_config(path):
    try:
        return open(path).read()
    except FileNotFoundError:
        return None
