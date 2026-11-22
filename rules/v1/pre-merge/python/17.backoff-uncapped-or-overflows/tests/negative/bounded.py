import time

import requests

MAX_RETRIES = 3


def fetch(url):
    for attempt in range(MAX_RETRIES):
        try:
            return requests.get(url, timeout=10)
        except requests.RequestException:
            time.sleep(2 ** attempt)
    raise RuntimeError("gave up")
