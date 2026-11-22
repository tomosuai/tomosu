import time


def wait_until(deadline):
    time.sleep(max(0, deadline - time.monotonic()))
