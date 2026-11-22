import time


def wait_until(deadline):
    time.sleep(deadline - time.monotonic())  # expect-finding
