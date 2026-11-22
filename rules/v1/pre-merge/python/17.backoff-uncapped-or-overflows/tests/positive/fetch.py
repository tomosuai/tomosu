import time

import requests


def fetch(url):
    for attempt in range(12):
        try:
            return requests.get(url, timeout=10)
        except requests.RequestException:
            time.sleep(2 ** attempt)  # expect-finding
    raise RuntimeError("gave up")
