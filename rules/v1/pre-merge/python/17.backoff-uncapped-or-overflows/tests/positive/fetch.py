import time

import requests


def fetch(url):
    attempt = 0
    while True:
        try:
            return requests.get(url, timeout=10)
        except requests.RequestException:
            time.sleep(2 ** attempt)  # expect-finding
            attempt += 1
