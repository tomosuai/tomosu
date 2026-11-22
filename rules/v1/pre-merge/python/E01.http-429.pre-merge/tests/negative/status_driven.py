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
        # Honours the server's Retry-After before falling back to its own backoff.
        resp = None
        for n in range(self.attempts + 1):
            resp = self.http.request(method, path, json=payload)
            if resp.status_code < 400:
                return resp
            if not should_retry(resp.status_code) or n == self.attempts:
                return resp
            hint = resp.headers.get("Retry-After")
            time.sleep(float(hint) if hint else random.uniform(0, 0.1 * 2 ** n))
        return resp


def wait_for_export(url):
    # Polls a job until it finishes: the status is the job's, not a throttling answer.
    while True:
        resp = httpx.get(url, timeout=5.0)
        if resp.status_code == 200 and resp.json()["state"] == "done":
            return resp.json()
        time.sleep(5.0)
