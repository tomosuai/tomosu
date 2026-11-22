import random
import time

import httpx

RETRYABLE = frozenset({408, 429, 500, 502, 503, 504})


def should_retry(code):
    return code in RETRYABLE


class CatalogClient:
    def __init__(self, base_url, attempts=3):
        self.http = httpx.Client(base_url=base_url, timeout=10.0)
        self.attempts = attempts

    def call(self, method, path, payload=None):
        resp = None
        for n in range(self.attempts + 1):  # expect-finding
            try:
                resp = self.http.request(method, path, json=payload)
            except httpx.ConnectError:
                if n == self.attempts:
                    raise
                time.sleep(random.uniform(0, 0.1 * 2 ** n))
                continue
            if resp.status_code < 400:
                return resp
            if not should_retry(resp.status_code) or n == self.attempts:
                return resp
            time.sleep(random.uniform(0, 0.1 * 2 ** n))
        return resp


def pull_feed(url):
    while True:  # expect-finding
        resp = httpx.get(url, timeout=5.0)
        if resp.status_code not in RETRYABLE_STATUS_CODES:
            break
        time.sleep(1.0)
    return resp


RETRYABLE_STATUS_CODES = (429, 503)
