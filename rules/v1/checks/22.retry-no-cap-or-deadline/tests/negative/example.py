import time
import redis

r = redis.Redis()


def wait_for_lock(name, deadline_s=30):
    deadline = time.monotonic() + deadline_s
    while True:
        try:
            if r.set(name, 1, nx=True, ex=30):
                return True
        except redis.ConnectionError:
            if time.monotonic() > deadline:
                raise
        time.sleep(1)
