import time

import requests


def fetch_rates(url):
    for attempt in range(5):  # expect-finding
        try:
            resp = requests.get(url, timeout=5)
            resp.raise_for_status()
            return resp.json()
        except requests.HTTPError:
            time.sleep(2 ** attempt)
    raise RuntimeError("rates unavailable")
