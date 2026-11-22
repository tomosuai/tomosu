import random
import time

import requests


def fetch(url):
    for attempt in range(12):
        try:
            return requests.get(url, timeout=10)
        except requests.RequestException:
            time.sleep(min(30, 2 ** attempt) * random.random())
    raise RuntimeError("gave up")
