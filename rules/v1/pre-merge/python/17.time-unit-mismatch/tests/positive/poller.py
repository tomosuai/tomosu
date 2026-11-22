import time

import requests

POLL_INTERVAL = 15000  # meant as 15 s


def poll(url):
    while True:
        requests.get(url, timeout=12500)  # expect-finding
        time.sleep(POLL_INTERVAL)  # expect-finding
