import time

import requests


def fetch_rates(url):
    for attempt in range(5):
        try:
            resp = requests.get(url, timeout=5)
            resp.raise_for_status()
            return resp.json()
        except requests.HTTPError as e:
            delay = e.response.headers.get("Retry-After")
            time.sleep(float(delay) if delay else 2 ** attempt)
    raise RuntimeError("rates unavailable")


def fetch_once(url):
    resp = requests.get(url, timeout=5)
    resp.raise_for_status()
    return resp.json()
