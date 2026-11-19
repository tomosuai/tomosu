import time
import redis

r = redis.Redis()


def wait_for_lock(name):
    while True:  # expect-finding
        try:
            if r.set(name, 1, nx=True, ex=30):
                return True
        except redis.ConnectionError:
            pass
        time.sleep(1)
